package gx

import (
	"context"
	"errors"
	"log"
	"net/http"
	"runtime/debug"
	"strings"
	"time"
)

// Navigation selects how a link between two pages with a shared layout
// loads (REQ-RTE-12).
type Navigation uint8

const (
	// FullNavigation loads every link as a full page.
	FullNavigation Navigation = iota
	// MorphNavigation fetches only the slot of the deepest shared layout.
	MorphNavigation
)

// PrefetchMode selects when a link of a morph navigation loads its page
// before the click (REQ-RTE-12). The attribute data-gx-prefetch="hover",
// "viewport" or "none" on a link overrides the mode of the app.
type PrefetchMode uint8

const (
	// PrefetchNone loads a page only when the user clicks its link.
	PrefetchNone PrefetchMode = iota
	// PrefetchHover loads a page 100 ms after the pointer or the focus
	// comes to its link, or after a touch on the link.
	PrefetchHover
	// PrefetchViewport loads a page when its link comes into the viewport.
	PrefetchViewport
)

// navSetting is one option of Nav: KeepFocus or a Prefetch mode. Bit 0 is
// KeepFocus; the bits above it hold the PrefetchMode.
type navSetting uint8

// KeepFocus is an option of Nav. After a morph navigation, focus stays where
// it is and no live region announces the new page (REQ-RTE-12).
const KeepFocus navSetting = 1

// Prefetch is an option of Nav. It sets when the links of the pages load
// their page before the click (REQ-RTE-12). The runtime keeps each answer
// for 10 s, and a write request clears the answers that it keeps.
func Prefetch(mode PrefetchMode) navSetting { return navSetting(mode) << 1 }

// Nav sets the navigation mode of the routes that follow it in a Group
// (REQ-RTE-12). KeepFocus and Prefetch are options of MorphNavigation, for
// example gx.Nav(gx.MorphNavigation, gx.KeepFocus,
// gx.Prefetch(gx.PrefetchHover)). Nav panics when it gets an option with
// FullNavigation.
func Nav(mode Navigation, opts ...navSetting) navOption {
	o := navOption{mode: mode}
	for _, s := range opts {
		if mode != MorphNavigation {
			panic("gx: gx.KeepFocus and gx.Prefetch need gx.Nav(gx.MorphNavigation, ...)")
		}
		if s&KeepFocus != 0 {
			o.keepFocus = true
		}
		if m := PrefetchMode(s >> 1); m != PrefetchNone {
			o.prefetch = m
		}
	}
	return o
}

// navOption is the navigation of the routes of a Group and its options.
type navOption struct {
	mode      Navigation
	keepFocus bool
	prefetch  PrefetchMode
}

// slotNode is the layout slot a partial navigation patches. The
// display:contents keeps the layout's own box model. The slot carries the
// options of the navigation, so the runtime reads them from the page, and
// the hash of its layout, which the runtime sends back with Gx-Layouts
// (REQ-RTE-12).
func slotNode(id, hash string, nav navOption, children Node) Node {
	attrs := Attrs{
		{Key: "data-gx-slot", Value: id},
		{Key: "style", Value: "display:contents"},
	}
	if hash != "" {
		attrs = append(attrs, Attr{Key: layoutHashAttr, Value: hash})
	}
	if nav.keepFocus {
		attrs = append(attrs, Attr{Key: "data-gx-keep-focus", Value: ""})
	}
	switch nav.prefetch {
	case PrefetchHover:
		attrs = append(attrs, Attr{Key: "data-gx-prefetch", Value: "hover"})
	case PrefetchViewport:
		attrs = append(attrs, Attr{Key: "data-gx-prefetch", Value: "viewport"})
	}
	return El("div", attrs, children)
}

// layoutHashAttr is the attribute of a slot that holds the hash of its
// layout (REQ-RTE-12).
const layoutHashAttr = "data-gx-layout-hash"

// chainLoader is a handler that can load its layout chain for a partial
// navigation.
type chainLoader interface {
	loadChain(*Ctx) (Node, []any, error)
	layoutIDs() []string
	layoutHashes(*http.Request, []any) []string
	wrapFrom(Node, []any, int, []string) Node
	pendingView() *pendingView
}

// navHandler answers a click between two pages that share a layout with a
// slot patch instead of a full page (REQ-RTE-12).
type navHandler struct {
	inner   Handler
	layouts bool
}

func (h *navHandler) Pattern() string { return h.inner.Pattern() }

func (h *navHandler) hasStatic() bool {
	if sp, ok := h.inner.(interface{ hasStatic() bool }); ok {
		return sp.hasStatic()
	}
	return false
}

func (h *navHandler) staticInputs() ([]any, error) {
	if sp, ok := h.inner.(interface{ staticInputs() ([]any, error) }); ok {
		return sp.staticInputs()
	}
	return nil, nil
}

func (h *navHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	chain, ok := h.inner.(chainLoader)
	if !ok || r.Header.Get("Gx-Nav") == "" {
		h.inner.ServeHTTP(w, r)
		return
	}
	// A document request of the same URL gets the page, not the patches
	// of this answer, from the HTTP cache.
	w.Header().Add("Vary", "Gx-Nav")
	serverIDs := chain.layoutIDs()
	clientIDs, clientHashes := splitLayouts(r.Header.Get("Gx-Layouts"))
	common := commonPrefix(serverIDs, clientIDs)
	if len(serverIDs) > 0 && common == 0 {
		// No shared layout: the runtime loads the page in full, so the
		// answer has no body and no loader runs (REQ-RTE-12).
		w.Header().Set("Gx-Nav", "full")
		w.WriteHeader(http.StatusOK)
		return
	}
	adapter := AdapterOf(r)
	if adapter == nil {
		http.Error(w, "gx: navigation needs an adapter", http.StatusInternalServerError)
		return
	}
	// The answer goes into a buffer: a panic of a loader or a view then
	// answers the 500 error component in the slot, with no part of the
	// broken page, as an error of a loader does. A plain 500 makes the
	// runtime load the URL in full, and the loader runs a second time.
	// A pending view or a deferred section sends the answer before its
	// end: a panic after that answers the error component in the slot
	// with the status 200 that went out (REQ-RTE-12).
	s := &navStream{w: w, b: newBufferedWriter()}
	if !navRecover(r, func() { navAnswer(s, r, adapter, chain, serverIDs, clientHashes, common) }) {
		if s.started {
			navLateError(w, r, adapter, errNavPanic, slotTarget(serverIDs, common))
			flushWriter(w)
			return
		}
		s.b = newBufferedWriter()
		navError(s.b, r, adapter, errNavPanic, serverIDs, common)
	}
	if !s.started {
		s.send()
	}
}

// navStream is the answer of a partial navigation. It stays in a buffer
// until a frame must go out before the end of the answer: the pending view
// of the page, or the page frame of a page with deferred sections
// (REQ-RTE-12).
type navStream struct {
	w http.ResponseWriter
	b *bufferedWriter
	// started is true when the status of the answer went out: the
	// frames that follow go to w.
	started bool
}

// out returns the writer of the next frame.
func (s *navStream) out() http.ResponseWriter {
	if s.started {
		return s.w
	}
	return s.b
}

// send writes the buffer to the answer and flushes it. The frames after it
// go straight to the answer.
func (s *navStream) send() {
	if !s.started {
		s.started = true
		header := s.w.Header()
		for k, v := range s.b.header {
			header[k] = append(header[k], v...)
		}
		if s.b.status != 0 {
			s.w.WriteHeader(s.b.status)
		}
		_, _ = s.w.Write(s.b.body.Bytes())
	}
	flushWriter(s.w)
}

// flushWriter sends the bytes so far to the client.
func flushWriter(w http.ResponseWriter) {
	_ = http.NewResponseController(w).Flush()
}

// streams reports whether the adapter writes its answer as a stream of
// frames: an Adapter with the method Streams() bool that returns true. One
// answer of a morph navigation can then hold the frames of more than one
// Respond call (REQ-RTE-12).
func streams(adapter Adapter) bool {
	s, ok := adapter.(interface{ Streams() bool })
	return ok && s.Streams()
}

// slotTarget returns the selector of the slot of the deepest shared layout,
// or the body when the page shares no layout.
func slotTarget(serverIDs []string, common int) string {
	if common > 0 {
		return `[data-gx-slot="` + serverIDs[common-1] + `"]`
	}
	return "body"
}

// errNavPanic is the error of a panic of a navigation answer.
var errNavPanic = errors.New("gx: panic")

// navRecover runs fn and reports whether it returned. A panic is logged; a
// dev build keeps it for the overlay (REQ-DEV-06).
func navRecover(r *http.Request, fn func()) (ok bool) {
	defer func() {
		v := recover()
		if v == nil {
			return
		}
		if v == http.ErrAbortHandler || devMode.Load() {
			panic(v)
		}
		log.Printf("gx: panic serving %s %s: %v\n%s", r.Method, r.URL.Path, v, debug.Stack())
		ok = false
	}()
	fn()
	return true
}

// navAnswer loads the layout chain of a partial navigation and answers with
// the patches of the page (REQ-RTE-12). The pending view of the page goes
// first when the loaders are slow, and the deferred sections of the page
// follow the page frame when an adapter streams.
func navAnswer(s *navStream, r *http.Request, adapter Adapter, chain chainLoader, serverIDs, clientHashes []string, common int) {
	ctx := &Ctx{W: s.b, R: r}
	stream := streams(adapter)
	slot := slotTarget(serverIDs, common)
	var page Node
	var props []any
	var err error
	if pv := chain.pendingView(); pv != nil && stream && common > 0 &&
		r.Header.Get("Gx-Prefetch") == "" && r.Header.Get("Gx-Dev-Reload") == "" {
		page, props, err = navLoadPending(s, ctx, adapter, chain, pv, slot)
	} else {
		page, props, err = chain.loadChain(ctx)
	}
	if err != nil {
		if s.started {
			navLateError(s.w, r, adapter, err, slot)
			flushWriter(s.w)
			return
		}
		navError(s.b, r, adapter, err, serverIDs, common)
		return
	}
	if hasRouteSheets() && !s.started {
		// The runtime links the stylesheet of this page before it
		// applies the patch, in the place of the stylesheet of now
		// (REQ-STY-13).
		s.b.Header().Set("Gx-Sheet", stylesheetURL(r.Pattern))
	}
	hashes := chain.layoutHashes(r, props)
	full := chain.wrapFrom(page, props, 0, hashes)
	head := HeadOf(full)
	res := &Response{Navigate: true, Head: &head}
	var node Node
	if common > 0 && sameHashes(hashes, clientHashes, common) {
		node = chain.wrapFrom(page, props, common, hashes)
		res.Patches = append(res.Patches, ElementPatch{Mode: ModeInner, Target: slot, Node: node})
	} else {
		// A kept layout shows data that changed, or the page has no
		// layout: one morph of the body with the full tree. The morph
		// keeps the nodes that did not change (REQ-RTE-12).
		node = full
		res.Patches = append(res.Patches, ElementPatch{Mode: ModeInner, Target: "body", Node: full})
	}
	// The deferred values of the layouts in the answer start now.
	startAwaits(r, node)
	if !stream || !defersUsed.Load() {
		respondNav(s.out(), r, adapter, res)
		if s.started {
			flushWriter(s.w)
		}
		return
	}
	// The page frame holds the fallback of each section, and each section
	// follows in the same answer when its value is ready.
	sections := &awaitSections{}
	respondNav(s.out(), r.WithContext(context.WithValue(r.Context(), sectionsKey{}, sections)), adapter, res)
	if len(sections.nodes) == 0 {
		if s.started {
			flushWriter(s.w)
		}
		return
	}
	s.send()
	navSections(s.w, r, adapter, sections)
}

// navLoadPending loads the layout chain. When the loaders are not done
// after the delay of the pending view, the answer starts with the pending
// view in the slot (REQ-RTE-12).
func navLoadPending(s *navStream, ctx *Ctx, adapter Adapter, chain chainLoader, pv *pendingView, slot string) (Node, []any, error) {
	type loaded struct {
		page     Node
		props    []any
		err      error
		panicked any
	}
	done := make(chan loaded, 1)
	go func() {
		var l loaded
		// A panic of the chain goes to the request goroutine, where
		// navRecover recovers it.
		defer func() {
			if v := recover(); v != nil {
				l = loaded{panicked: v}
			}
			done <- l
		}()
		l.page, l.props, l.err = chain.loadChain(ctx)
	}()
	timer := time.NewTimer(pv.delay)
	defer timer.Stop()
	var l loaded
	select {
	case l = <-done:
	case <-timer.C:
		if node, ok := pv.node(ctx.R); ok {
			s.pending(ctx.R, adapter, slot, node, pv.min)
		}
		l = <-done
	}
	if l.panicked != nil {
		panic(l.panicked)
	}
	return l.page, l.props, l.err
}

// pending sends the pending view of the page into the slot. The status 200
// and the header go out with it; the loaders still run, and the headers
// that they set stay out of the answer.
func (s *navStream) pending(r *http.Request, adapter Adapter, slot string, node Node, min time.Duration) {
	s.started = true
	if hasRouteSheets() {
		s.w.Header().Set("Gx-Sheet", stylesheetURL(r.Pattern))
	}
	respondNav(s.w, r, adapter, &Response{
		Pending:    true,
		PendingMin: min,
		Patches:    []Patch{ElementPatch{Mode: ModeInner, Target: slot, Node: node}},
	})
	flushWriter(s.w)
}

// navSections sends the frame of each deferred section of the page frame
// when its value is ready, in the order of the values. It stops when the
// client goes away: a newer navigation aborts the answer (REQ-RTE-12).
func navSections(w http.ResponseWriter, r *http.Request, adapter Adapter, sections *awaitSections) {
	ready := make(chan int, len(sections.nodes))
	for i, a := range sections.nodes {
		go func() {
			if a.d.wait(r.Context()) {
				ready <- i
			}
		}()
	}
	for range sections.nodes {
		var i int
		select {
		case i = <-ready:
		case <-r.Context().Done():
			return
		}
		id := sections.ids[i]
		respondNav(w, r, adapter, &Response{Patches: []Patch{ElementPatch{
			Target: idSelector(id),
			Node:   awaitSection(id, false, sections.nodes[i].resolve(r)),
		}}})
		flushWriter(w)
	}
}

// navLateError answers an error after the status 200 went out: the error
// component of its status goes into the slot, and a redirect becomes a
// redirect patch (REQ-RTE-10, REQ-RTE-12).
func navLateError(w http.ResponseWriter, r *http.Request, adapter Adapter, err error, slot string) {
	var re *redirectError
	if errors.As(err, &re) {
		respondNav(w, r, adapter, &Response{Patches: []Patch{RedirectPatch{URL: re.url}}})
		return
	}
	node := errorComponent(r, statusFor(err))
	head := HeadOf(node)
	respondNav(w, r, adapter, &Response{
		Navigate: true,
		Head:     &head,
		Patches:  []Patch{ElementPatch{Mode: ModeInner, Target: slot, Node: node}},
	})
}

// navError answers the error of a loader of a partial navigation. A
// redirect, and a status with no error component, get the answer of a page.
// An error component goes into the slot of the deepest shared layout with
// the status of the error: the layouts around it stay (REQ-RTE-10,
// REQ-RTE-12).
func navError(w http.ResponseWriter, r *http.Request, adapter Adapter, err error, serverIDs []string, common int) {
	var re *redirectError
	status := statusFor(err)
	views, _ := r.Context().Value(errorViewsKey{}).(map[int]func(*Ctx) Node)
	view := views[status]
	if errors.As(err, &re) || view == nil {
		renderError(w, r, err)
		return
	}
	node := view(&Ctx{W: w, R: r})
	head := HeadOf(node)
	target := "body"
	if common > 0 {
		target = `[data-gx-slot="` + serverIDs[common-1] + `"]`
	}
	respondNav(w, r, adapter, &Response{
		Navigate: true,
		Head:     &head,
		Status:   status,
		Patches:  []Patch{ElementPatch{Mode: ModeInner, Target: target, Node: node}},
	})
}

// respondNav writes the answer of a partial navigation through the adapter.
// The Cache-Control of a loader with no-store stays on the answer, so the
// runtime keeps no copy of the page (REQ-RTE-12): the adapter sets a header
// of its own.
func respondNav(w http.ResponseWriter, r *http.Request, adapter Adapter, res *Response) {
	if cc := w.Header().Get("Cache-Control"); strings.Contains(cc, "no-store") {
		w = &cacheControlWriter{ResponseWriter: w, value: cc}
	}
	if err := adapter.Respond(w, r, res); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

// cacheControlWriter puts its Cache-Control value back before the header
// goes out.
type cacheControlWriter struct {
	http.ResponseWriter
	value string
}

func (c *cacheControlWriter) WriteHeader(status int) {
	c.Header().Set("Cache-Control", c.value)
	c.ResponseWriter.WriteHeader(status)
}

func (c *cacheControlWriter) Write(p []byte) (int, error) {
	c.Header().Set("Cache-Control", c.value)
	return c.ResponseWriter.Write(p)
}

func (c *cacheControlWriter) Flush() {
	c.Header().Set("Cache-Control", c.value)
	if f, ok := c.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (c *cacheControlWriter) Unwrap() http.ResponseWriter { return c.ResponseWriter }

// sameHashes reports whether the browser holds each of the first n layouts
// with the hash of the server. A layout with no hash, from a page of an
// earlier build, differs.
func sameHashes(server, client []string, n int) bool {
	if len(server) < n || len(client) < n {
		return false
	}
	for i := 0; i < n; i++ {
		if server[i] == "" || server[i] != client[i] {
			return false
		}
	}
	return true
}

// splitLayouts parses the list that the runtime sends back: "id=hash" for
// each layout slot of the page, from the root layout inwards. The id of an
// entry with no hash has an empty hash.
func splitLayouts(header string) (ids, hashes []string) {
	if header == "" {
		return nil, nil
	}
	for _, part := range strings.Split(header, ",") {
		if part = strings.TrimSpace(part); part == "" {
			continue
		}
		id, hash := part, ""
		if i := strings.LastIndexByte(part, '='); i >= 0 {
			id, hash = part[:i], part[i+1:]
		}
		ids = append(ids, id)
		hashes = append(hashes, hash)
	}
	return ids, hashes
}

// commonPrefix returns the number of equal leading entries.
func commonPrefix(a, b []string) int {
	n := 0
	for n < len(a) && n < len(b) && a[n] == b[n] {
		n++
	}
	return n
}
