package gx

import (
	"errors"
	"log"
	"net/http"
	"runtime/debug"
	"strings"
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
	b := newBufferedWriter()
	if !navRecover(r, func() { navAnswer(b, r, adapter, chain, serverIDs, clientHashes, common) }) {
		b = newBufferedWriter()
		navError(b, r, adapter, errNavPanic, serverIDs, common)
	}
	header := w.Header()
	for k, v := range b.header {
		header[k] = append(header[k], v...)
	}
	if b.status != 0 {
		w.WriteHeader(b.status)
	}
	_, _ = w.Write(b.body.Bytes())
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
// the patches of the page (REQ-RTE-12).
func navAnswer(w http.ResponseWriter, r *http.Request, adapter Adapter, chain chainLoader, serverIDs, clientHashes []string, common int) {
	ctx := &Ctx{W: w, R: r}
	page, props, err := chain.loadChain(ctx)
	if err != nil {
		navError(w, r, adapter, err, serverIDs, common)
		return
	}
	if hasRouteSheets() {
		// The runtime links the stylesheet of this page before it
		// applies the patch, in the place of the stylesheet of now
		// (REQ-STY-13).
		w.Header().Set("Gx-Sheet", stylesheetURL(r.Pattern))
	}
	hashes := chain.layoutHashes(r, props)
	full := chain.wrapFrom(page, props, 0, hashes)
	head := HeadOf(full)
	res := &Response{Navigate: true, Head: &head}
	if common > 0 && sameHashes(hashes, clientHashes, common) {
		res.Patches = append(res.Patches, ElementPatch{
			Mode:   ModeInner,
			Target: `[data-gx-slot="` + serverIDs[common-1] + `"]`,
			Node:   chain.wrapFrom(page, props, common, hashes),
		})
	} else {
		// A kept layout shows data that changed, or the page has no
		// layout: one morph of the body with the full tree. The morph
		// keeps the nodes that did not change (REQ-RTE-12).
		res.Patches = append(res.Patches, ElementPatch{Mode: ModeInner, Target: "body", Node: full})
	}
	respondNav(w, r, adapter, res)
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
