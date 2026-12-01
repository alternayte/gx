package gx

import (
	"bytes"
	"context"
	"fmt"
	"hash/fnv"
	"log"
	"net/http"
	"runtime"
	"runtime/debug"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

// pendingView is the pending view of a page and its times (REQ-RTE-12).
type pendingView struct {
	delay time.Duration
	min   time.Duration
	// node binds the route input of the request and returns the view. It
	// is false when the input does not bind: the page then answers its
	// own error.
	node func(*http.Request) (Node, bool)
}

// pendingOption is one option of Pending: PendingDelay or PendingMin.
type pendingOption func(*pendingView)

// PendingDelay is an option of Pending. It sets the time that the loaders of
// a morph navigation can take before the slot shows the pending view. The
// default is 150 ms: a fast page never shows the pending view.
func PendingDelay(d time.Duration) pendingOption {
	return func(p *pendingView) { p.delay = d }
}

// PendingMin is an option of Pending. It sets the minimum time that the
// slot shows the pending view. The default is 300 ms: a page that arrives
// just after the pending view does not flicker.
func PendingMin(d time.Duration) pendingOption {
	return func(p *pendingView) { p.min = d }
}

// Pending sets the pending view of the page (REQ-RTE-12). When the loaders
// of a morph navigation to the page are not done after the delay, the slot
// shows the view until the page arrives. The view gets the bound route
// input. A full load, a prefetch and the htmx adapter never show it.
//
// When the pending view goes out, the answer has its status 200 and its
// headers: a header that a loader sets does not reach the browser. Set
// such a header, for example Cache-Control: no-store, in a middleware.
func (p *page[In, P]) Pending(view func(In) Node, opts ...pendingOption) *page[In, P] {
	pv := &pendingView{delay: 150 * time.Millisecond, min: 300 * time.Millisecond}
	for _, o := range opts {
		o(pv)
	}
	bind := p.bind
	pv.node = func(r *http.Request) (Node, bool) {
		in, err := bind(r)
		if err != nil {
			return nil, false
		}
		return view(in), true
	}
	p.pending = pv
	return p
}

func (p *page[In, P]) pendingView() *pendingView { return p.pending }

// Deferred is a value of a loader that its view can show after the rest of
// the page (REQ-RTE-12). gx.Defer makes it, and gx.Await shows it.
type Deferred[T any] struct {
	d *deferred
	v *T
}

// deferred is the untyped state of one Deferred value.
type deferred struct {
	// site names the Defer call: it is the base of the id of the
	// section, so the id is the same on each render.
	site string
	run  func(*Ctx) error
	once sync.Once
	done chan struct{}
	err  error
}

// defersUsed is true after the first call of Defer. An app that never
// defers a value pays for no walk of its pages.
var defersUsed atomic.Bool

// Defer makes a deferred value of a loader (REQ-RTE-12). Return it in a
// field of type gx.Deferred[T] of the props, and show it with gx.Await. The
// function starts when the loader returns, in a goroutine of its own, with
// the request of the page. Its c.W writes nowhere: the answer can be out
// before the value is ready. A newer navigation cancels c.R.Context().
//
// In a morph navigation, the page shows at once with the fallback of each
// section, and each section follows in the same answer when its value is
// ready. A full load, a static export and the htmx adapter wait for each
// value and send the whole page.
func Defer[T any](fn func(*Ctx) (T, error)) Deferred[T] {
	defersUsed.Store(true)
	_, file, line, _ := runtime.Caller(1)
	sum := fnv.New32a()
	sum.Write([]byte(file + ":" + strconv.Itoa(line)))
	v := new(T)
	d := &deferred{site: strconv.FormatUint(uint64(sum.Sum32()), 36), done: make(chan struct{})}
	d.run = func(c *Ctx) error {
		val, err := fn(c)
		*v = val
		return err
	}
	return Deferred[T]{d: d, v: v}
}

// start runs the function of the value one time.
func (d *deferred) start(r *http.Request) {
	d.once.Do(func() {
		r = requestOr(r)
		c := &Ctx{W: &discardWriter{header: http.Header{}}, R: r}
		go func() {
			defer close(d.done)
			defer func() {
				if v := recover(); v != nil {
					log.Printf("gx: panic in a deferred value of %s %s: %v\n%s", r.Method, r.URL.Path, v, debug.Stack())
					d.err = fmt.Errorf("gx: panic: %v", v)
				}
			}()
			d.err = d.run(c)
			if d.err != nil && r.Context().Err() == nil {
				log.Printf("gx: deferred value of %s %s: %v", r.Method, r.URL.Path, d.err)
			}
		}()
	})
}

// wait reports whether the value is ready before ctx ends.
func (d *deferred) wait(ctx context.Context) bool {
	select {
	case <-d.done:
		return true
	case <-ctx.Done():
		select {
		case <-d.done:
			return true
		default:
			return false
		}
	}
}

// Await shows a deferred value (REQ-RTE-12). The section shows fallback
// until the value is ready, then view of the value. An error of the value
// shows the error component of its status in the section only. The rest of
// the page stays.
//
// The section is an element gx-await with the style display:contents and
// an id that is the same on each render of the page. It has
// aria-busy="true" while it shows the fallback. It never takes focus.
func Await[T any](d Deferred[T], fallback Node, view func(T) Node) Node {
	if d.d == nil {
		panic("gx: gx.Await needs a value of gx.Defer")
	}
	v := d.v
	return &awaitNode{d: d.d, fallback: fallback, view: func() Node { return view(*v) }}
}

// awaitNode is the section of one gx.Await.
type awaitNode struct {
	d        *deferred
	fallback Node
	view     func() Node
	once     sync.Once
	out      Node
}

func (*awaitNode) node() {}

// resolve waits for the value and returns the content of the section: the
// view of the value, or the error component of its status. When the client
// goes away first, it is the fallback.
func (a *awaitNode) resolve(r *http.Request) Node {
	a.once.Do(func() {
		r = requestOr(r)
		a.d.start(r)
		if !a.d.wait(r.Context()) {
			a.out = a.fallback
			return
		}
		if a.d.err != nil {
			a.out = errorComponent(r, statusFor(a.d.err))
			return
		}
		a.out = a.view()
		startAwaits(r, a.out)
	})
	return a.out
}

// render writes the section. The hash of a layout has the fallback. The
// page frame of a morph navigation has the fallback, and the section goes
// on the list of the answer. Each other render waits for the value.
func (a *awaitNode) render(b *bytes.Buffer, st *renderState) {
	if st.stable {
		renderNode(b, a.fallback, st)
		return
	}
	id := st.awaitID(a.d.site)
	if st.sections != nil {
		st.sections.add(id, a)
		renderNode(b, awaitSection(id, true, a.fallback), st)
		return
	}
	renderNode(b, awaitSection(id, false, a.resolve(st.request)), st)
}

// awaitSection returns the element of a section.
func awaitSection(id string, busy bool, children Node) Node {
	attrs := Attrs{{Key: "id", Value: id}, {Key: "style", Value: "display:contents"}}
	if busy {
		attrs = append(attrs, Attr{Key: "aria-busy", Value: "true"})
	}
	return El("gx-await", attrs, children)
}

// awaitID returns the id of the next section of a Defer call in the render.
func (st *renderState) awaitID(site string) string {
	if st.awaits == nil {
		st.awaits = map[string]int{}
	}
	n := st.awaits[site]
	st.awaits[site] = n + 1
	if n == 0 {
		return "gx-await-" + site
	}
	return "gx-await-" + site + "-" + strconv.Itoa(n)
}

// awaitSections lists the sections of a page frame that still wait for
// their value.
type awaitSections struct {
	ids   []string
	nodes []*awaitNode
}

func (s *awaitSections) add(id string, a *awaitNode) {
	s.ids = append(s.ids, id)
	s.nodes = append(s.nodes, a)
}

type sectionsKey struct{}

// startAwaits starts the deferred value of each section of a tree, so the
// values load at the same time.
func startAwaits(r *http.Request, n Node) {
	if !defersUsed.Load() {
		return
	}
	switch t := n.(type) {
	case fragNode:
		for _, c := range t {
			startAwaits(r, c)
		}
	case *elNode:
		for _, c := range t.children {
			startAwaits(r, c)
		}
	case *tmplNode:
		for _, d := range t.dyn() {
			startAwaits(r, d)
		}
	case *tmplElNode:
		for _, d := range t.inner() {
			startAwaits(r, d)
		}
	case *awaitNode:
		t.d.start(r)
		startAwaits(r, t.fallback)
	}
}

// errorComponent returns the error component of a status, or the status
// text when the app has none (REQ-RTE-10).
func errorComponent(r *http.Request, status int) Node {
	views, _ := r.Context().Value(errorViewsKey{}).(map[int]func(*Ctx) Node)
	if view := views[status]; view != nil {
		return view(&Ctx{W: &discardWriter{header: http.Header{}}, R: r})
	}
	return El("p", nil, Text(http.StatusText(status)))
}

// requestOr returns r, or a plain GET request for a render with no request.
func requestOr(r *http.Request) *http.Request {
	if r != nil {
		return r
	}
	plain, _ := http.NewRequest(http.MethodGet, "/", nil)
	return plain
}

// discardWriter is the writer of a Ctx whose answer is out of reach: it
// keeps a header of its own and drops the bytes.
type discardWriter struct{ header http.Header }

func (d *discardWriter) Header() http.Header         { return d.header }
func (d *discardWriter) Write(p []byte) (int, error) { return len(p), nil }
func (d *discardWriter) WriteHeader(int)             {}
