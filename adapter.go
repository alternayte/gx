package gx

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strings"
	"sync"
)

// Adapter is the public hook between Gx and one hypermedia library
// (REQ-PLG-04). One adapter serves one app (P2).
//
// An adapter that writes its answer as a stream of frames, as the Datastar
// adapter does, can also have the method Streams() bool. When it returns
// true, one answer of a morph navigation holds the frames of more than one
// Respond call: the pending view, the page and each deferred section
// (REQ-RTE-12).
type Adapter interface {
	// Name identifies the adapter, for example "datastar".
	Name() string
	// Signals reports whether the adapter supports client signals and
	// client expressions (REQ-ACT-09).
	Signals() bool
	// Runtime returns the script nodes every page needs (request
	// lifecycle step 6), or nil.
	Runtime() Node
	// Assets returns static files keyed by their name below /_gx/.
	Assets() map[string][]byte
	// Respond writes the commands of an action or a navigation.
	Respond(w http.ResponseWriter, r *http.Request, res *Response) error
	// ReadSignals decodes the request signals into dst, a pointer.
	ReadSignals(r *http.Request, dst any) error
	// Invoke returns the attribute that makes an element invoke the
	// action at url with the HTTP method on its click (REQ-ACT-02). A
	// non-empty scope names the invoking component instance
	// (REQ-ACT-03). It returns the zero Attr for a method the client
	// cannot invoke.
	Invoke(method, url, scope string) Attr
	// On returns the attributes that make an element invoke an action
	// on an event, with the event modifiers (REQ-ACT-08). It returns
	// nil for an invocation that the adapter cannot express.
	On(inv Invocation) []Attr
}

var adapterMu sync.RWMutex
var adapterDefault Adapter

// SetAdapter sets the adapter of the process. New does this from
// Config.Adapter. Actions mounted outside a gx.App use the default.
func SetAdapter(a Adapter) {
	adapterMu.Lock()
	adapterDefault = a
	adapterMu.Unlock()
}

// AdapterOf returns the adapter of the request, or the process default.
func AdapterOf(r *http.Request) Adapter {
	if r != nil {
		if a, ok := r.Context().Value(adapterKey{}).(Adapter); ok {
			return a
		}
	}
	adapterMu.RLock()
	defer adapterMu.RUnlock()
	return adapterDefault
}

type adapterKey struct{}

// withAdapter installs the app adapter for the request.
func (a *App) withAdapter(h http.Handler) http.Handler {
	if a.adapter == nil {
		return h
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next := r.WithContext(context.WithValue(r.Context(), adapterKey{}, a.adapter))
		h.ServeHTTP(w, next)
	})
}

// wantsEventStream reports whether the request asks for patches rather than
// a page (request lifecycle step 7).
func wantsEventStream(r *http.Request) bool {
	if r.Header.Get("Datastar-Request") != "" || r.Header.Get("HX-Request") != "" {
		return true
	}
	return strings.Contains(r.Header.Get("Accept"), "text/event-stream")
}

// runtimeScripts returns the adapter script tags for one page.
func (a *App) runtimeScripts() Node {
	if a.adapter == nil {
		return nil
	}
	return a.versioned(a.adapter.Runtime())
}

// versioned puts the hash of the runtime set in each script URL of a node
// that names a runtime file at its old URL. An adapter names its files at
// /_gx/<name>; the page names them below the hash, as the files of Gx
// (REQ-RTE-21).
func (a *App) versioned(n Node) Node {
	switch t := n.(type) {
	case fragNode:
		out := make(fragNode, len(t))
		for i, c := range t {
			out[i] = a.versioned(c)
		}
		return out
	case *elNode:
		attrs := append(Attrs(nil), t.attrs...)
		for i, at := range attrs {
			if at.Key != "src" {
				continue
			}
			if name, ok := strings.CutPrefix(at.Value, BasePath()+"/_gx/"); ok {
				if _, known := a.runtime[name]; known {
					attrs[i].Value = a.runtimeURL(name)
				}
			}
		}
		return &elNode{name: t.name, attrs: attrs, children: t.children}
	}
	return n
}

// bufferedWriter captures a page response so the app can add the adapter
// runtime and the CSRF data before the response flushes.
type bufferedWriter struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func newBufferedWriter() *bufferedWriter {
	return &bufferedWriter{header: http.Header{}}
}

func (b *bufferedWriter) Header() http.Header { return b.header }

func (b *bufferedWriter) WriteHeader(status int) {
	if b.status == 0 {
		b.status = status
	}
}

func (b *bufferedWriter) Write(p []byte) (int, error) {
	if b.status == 0 {
		b.status = http.StatusOK
	}
	return b.body.Write(p)
}

// Flush does nothing: the app writes the whole response after the handler
// returns. An adapter can need a writer that flushes, also for an action
// call that did not ask for an event stream (REQ-ACT-10).
func (b *bufferedWriter) Flush() {}

// flush injects the adapter runtime and writes the buffered response.
//
// It returns the Link values of a page with status 200, for the early hints
// of the next request of the route.
func (a *App) flush(w http.ResponseWriter, r *http.Request, b *bufferedWriter, needs *runtimeNeeds) []string {
	status := b.status
	if status == 0 {
		status = http.StatusOK
	}
	body := b.body.Bytes()
	ct := b.header.Get("Content-Type")
	var links []string
	page := false
	if needs != nil && (needs.toast || needs.form || needs.nav) && needs.adapter && strings.Contains(ct, "text/html") {
		// A page with a form and no toaster gets the template too: the
		// form module then makes a toaster region (REQ-FRM-05). So does
		// a page with a slot, as a morph navigation can bring a form and
		// does not change the head. The navigation toast needs the
		// toaster of the page: with none, a failed navigation loads the
		// URL (REQ-RTE-12).
		needs.failed = failedToastTemplate(r, needs.nav && needs.toast)
	}
	if needs != nil && needs.nav && strings.Contains(b.header.Get("Cache-Control"), "no-store") {
		needs.noStore = true
	}
	switch {
	case needs != nil && needs.shell != nil && strings.Contains(ct, "text/html"):
		// A rendered fragment becomes a document at every status, so an
		// error view is styled too.
		body = a.document(body, needs)
		links = a.pageLinks(needs)
		page = true
	case status == http.StatusOK && strings.Contains(ct, "text/html"):
		body = a.inject(body, needs)
		links = a.pageLinks(needs)
		page = true
	}
	// The early hints of this request are a guess; the answer names the
	// files of this page.
	w.Header().Del("Link")
	for _, l := range links {
		w.Header().Add("Link", l)
	}
	for k, vs := range b.header {
		for _, v := range vs {
			w.Header().Add(k, v)
		}
	}
	if ct == "" {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
	}
	if page && status == http.StatusOK && pageTag(w, r, body, needs) {
		// The browser has these bytes (REQ-RTE-21).
		w.WriteHeader(http.StatusNotModified)
		return links
	}
	w.WriteHeader(status)
	_, _ = w.Write(body)
	if status != http.StatusOK {
		return nil
	}
	return links
}

// pageTag sets the ETag of a GET page from its bytes, and reports whether
// the request has the same tag (REQ-RTE-21). The loaders and the render ran:
// the tag saves the transfer. A page with a CSP nonce has no tag: a 304 would
// pair the body of before with a new nonce, and the browser would refuse
// each script. A partial navigation and a widget answer have no tag. A page
// that read a flash has no tag: a 304 must not hide the toasts (REQ-ACT-01).
func pageTag(w http.ResponseWriter, r *http.Request, body []byte, needs *runtimeNeeds) bool {
	if r == nil || (r.Method != http.MethodGet && r.Method != http.MethodHead) ||
		(needs != nil && needs.nonce != "") || r.Header.Get("Gx-Nav") != "" || isWidgetRequest(r) || flashOf(r) != nil {
		return false
	}
	// A tag of the app stays: the app knows the version of its page.
	tag := w.Header().Get("ETag")
	if tag == "" {
		sum := sha256.Sum256(body)
		tag = `"` + hex.EncodeToString(sum[:12]) + `"`
		w.Header().Set("ETag", tag)
	}
	if w.Header().Get("Cache-Control") == "" {
		// The browser asks each time, and a shared cache keeps no page
		// of one user.
		w.Header().Set("Cache-Control", "private, no-cache")
	}
	for _, have := range strings.Split(r.Header.Get("If-None-Match"), ",") {
		if have = strings.TrimPrefix(strings.TrimSpace(have), "W/"); have == tag || have == "*" {
			return true
		}
	}
	return false
}

// document writes the document shell around a rendered fragment: the
// doctype, the html element, a head with the charset, the viewport, the
// gx.Head output, the stylesheet link and the scripts, and the body. The
// stylesheet sits in the head, so the page never paints unstyled.
func (a *App) document(fragment []byte, needs *runtimeNeeds) []byte {
	props := needs.shell.props
	lang := props.Lang
	if lang == "" {
		lang = "en"
	}
	var b bytes.Buffer
	b.Grow(len(fragment) + len(needs.shell.head) + 512)
	b.WriteString(`<!doctype html><html lang="`)
	b.WriteString(escapeAttr(lang))
	b.WriteByte('"')
	if props.HtmlClass != "" {
		b.WriteString(` class="`)
		b.WriteString(escapeAttr(props.HtmlClass))
		b.WriteByte('"')
	}
	b.WriteString(`><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">`)
	if needs.theme {
		b.WriteString(stringNonce(a.themeRuntime(), needs.nonce))
	}
	b.WriteString(needs.shell.head)
	b.Write(a.headAssets(needs))
	b.WriteString(`</head><body`)
	if props.BodyClass != "" {
		b.WriteString(` class="`)
		b.WriteString(escapeAttr(props.BodyClass))
		b.WriteByte('"')
	}
	b.WriteByte('>')
	b.Write(fragment)
	b.WriteString(`</body></html>`)
	return b.Bytes()
}

// headAssets returns the stylesheet link and the scripts of one page. A page
// with no signals, actions, forms, navigation or behaviours ships no JS at
// all (NFR-04).
func (a *App) headAssets(needs *runtimeNeeds) []byte {
	var b bytes.Buffer
	pattern := ""
	if needs != nil {
		pattern = needs.pattern
	}
	if link := stylesheetLink(pattern); link != "" {
		b.WriteString(link)
	}
	if needs == nil {
		return b.Bytes()
	}
	for _, n := range a.scriptNodes(needs) {
		b.WriteString(stringNonce(n, needs.nonce))
	}
	b.WriteString(needs.failed)
	if needs.noStore {
		// The navigation module keeps no copy of this page for Back
		// (REQ-RTE-12).
		b.WriteString(`<meta name="gx-no-store">`)
	}
	return b.Bytes()
}

// scriptNodes returns the scripts of one page, in the order of the document.
func (a *App) scriptNodes(needs *runtimeNeeds) []Node {
	var out []Node
	if needs.island {
		// An island needs no adapter: its loader is its own module
		// (REQ-ISL-04).
		out = append(out, a.behaviorRuntime("island"))
	}
	if a.adapter == nil {
		return out
	}
	// Signals, actions and server answers need both scripts: the
	// runtime carries the CSRF wrapper and applies the frames the
	// adapter receives (SI-03). A behaviour needs only the core
	// runtime, and a plain page needs neither.
	if needs.adapter || needs.core {
		out = append(out, a.coreRuntime())
	}
	if needs.adapter {
		out = append(out, a.runtimeScripts())
	}
	// The morph navigation module runs after the core runtime: it uses
	// the core through __gx (REQ-RTE-12). The page links it in its head,
	// and the Link header names it with rel=modulepreload (NFR-04).
	if needs.nav {
		out = append(out, a.behaviorRuntime("nav"))
	}
	// Each behaviour module joins only the page that carries its
	// marker (REQ-REG-07).
	if needs.behavior {
		out = append(out, a.behaviorRuntime("behavior"))
	}
	if needs.tabs {
		out = append(out, a.behaviorRuntime("tabs"))
	}
	if needs.toast {
		out = append(out, a.behaviorRuntime("toast"))
	}
	if needs.overlay {
		out = append(out, a.behaviorRuntime("overlay"))
	}
	if needs.tool {
		out = append(out, a.behaviorRuntime("tool"))
	}
	// The topic module opens the stream of the topics of the page and
	// tells each listening element (REQ-ACT-22).
	if needs.topic && needs.adapter {
		out = append(out, a.behaviorRuntime("topic"))
	}
	// The form module submits a Gx form through the adapter and runs
	// live validation (REQ-FRM-05, REQ-FRM-06).
	if needs.form && needs.adapter {
		out = append(out, a.behaviorRuntime("forms"))
	}
	return out
}

// inject adds the stylesheet link and the scripts to a page that wrote its
// own document.
func (a *App) inject(page []byte, needs *runtimeNeeds) []byte {
	add := a.headAssets(needs)
	if len(add) == 0 {
		return page
	}
	for _, marker := range []string{"</head>", "</HEAD>", "</Head>"} {
		if i := bytes.Index(page, []byte(marker)); i >= 0 {
			out := make([]byte, 0, len(page)+len(add))
			out = append(out, page[:i]...)
			out = append(out, add...)
			out = append(out, page[i:]...)
			return out
		}
	}
	for _, marker := range []string{"</body>", "</BODY>", "</Body>"} {
		if i := bytes.Index(page, []byte(marker)); i >= 0 {
			out := make([]byte, 0, len(page)+len(add))
			out = append(out, page[:i]...)
			out = append(out, add...)
			out = append(out, page[i:]...)
			return out
		}
	}
	out := make([]byte, 0, len(page)+len(add))
	out = append(out, page...)
	out = append(out, add...)
	return out
}
