package gx_test

import (
	"bufio"
	"context"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/alternayte/gx"
	"github.com/alternayte/gx/adapters/datastar"
	"github.com/alternayte/gx/adapters/htmx"
)

type pendSlow struct{}

func (pendSlow) Pattern() string          { return "GET /slow" }
func (pendSlow) Bind(*http.Request) error { return nil }

type pendDefer struct{}

func (pendDefer) Pattern() string          { return "GET /defer" }
func (pendDefer) Bind(*http.Request) error { return nil }

// pendLayout is a layout with no data.
func pendLayout() any {
	return gx.Layout(func(c *gx.Ctx) (struct{}, error) { return struct{}{}, nil },
		func(_ struct{}, children gx.Node) gx.Node { return gx.El("main", nil, children) })
}

// pendHome is the page that the browser shows before a navigation.
func pendHome() gx.Handler {
	return gx.Page(func(c *gx.Ctx, in navPage) (int, error) { return 1, nil },
		func(int) gx.Node { return gx.El("h1", nil, gx.Text("a")) })
}

// release closes c one time: a test that fails early still lets its
// handlers end, so the server can close.
func release(c chan struct{}) {
	select {
	case <-c:
	default:
		close(c)
	}
}

// frame is one event of an event stream.
type frame struct{ event, data string }

// sseStream sends a morph navigation to a server and returns the answer.
func sseStream(t *testing.T, ctx context.Context, srv *httptest.Server, path, layouts string, extra ...string) (*http.Response, *bufio.Reader) {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, "GET", srv.URL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Gx-Nav", "1")
	req.Header.Set("Gx-Layouts", layouts)
	req.Header.Set("Datastar-Request", "true")
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("Accept-Encoding", "identity")
	for i := 0; i+1 < len(extra); i += 2 {
		req.Header.Set(extra[i], extra[i+1])
	}
	type answer struct {
		res *http.Response
		err error
	}
	got := make(chan answer, 1)
	go func() {
		res, err := srv.Client().Do(req)
		got <- answer{res, err}
	}()
	var a answer
	select {
	case a = <-got:
	case <-time.After(10 * time.Second):
		t.Fatal("no answer after 10 s")
	}
	if a.err != nil {
		t.Fatal(a.err)
	}
	res := a.res
	t.Cleanup(func() { res.Body.Close() })
	return res, bufio.NewReader(res.Body)
}

// nextFrame reads the next frame of a stream, or fails after 10 s.
func nextFrame(t *testing.T, br *bufio.Reader) frame {
	t.Helper()
	got := make(chan frame, 1)
	go func() {
		var f frame
		var data []string
		for {
			line, err := br.ReadString('\n')
			line = strings.TrimRight(line, "\n")
			if err != nil {
				got <- frame{event: "EOF"}
				return
			}
			if line == "" {
				if f.event != "" {
					f.data = strings.Join(data, "\n")
					got <- f
					return
				}
				continue
			}
			if v, ok := strings.CutPrefix(line, "event: "); ok {
				f.event = v
			} else if v, ok := strings.CutPrefix(line, "data: "); ok {
				data = append(data, v)
			}
		}
	}()
	select {
	case f := <-got:
		return f
	case <-time.After(10 * time.Second):
		t.Fatal("no frame after 10 s")
		return frame{}
	}
}

// TestREQ_RTE_12_PendingView checks issue 44: when the loaders of a morph
// navigation are slow, the answer starts with the pending view in the slot,
// marked with gx-pending and the minimum time, and the page frame follows
// in the same answer. A full load never has the pending view.
func TestREQ_RTE_12_PendingView(t *testing.T) {
	gate := make(chan struct{})
	slow := gx.Page(func(c *gx.Ctx, in pendSlow) (int, error) {
		<-gate
		return 1, nil
	}, func(int) gx.Node { return gx.El("h1", nil, gx.Text("slow page")) }).
		Pending(func(pendSlow) gx.Node { return gx.El("p", nil, gx.Text("loading")) }, gx.PendingDelay(time.Millisecond))
	app := gx.New(gx.Config{Adapter: datastar.Adapter()})
	app.Group("/", pendLayout(), gx.Nav(gx.MorphNavigation), gx.Collect(pendHome(), slow))
	held := navLayouts(t, app, "/a")
	id, _, _ := strings.Cut(held, "=")
	srv := httptest.NewServer(app)
	defer srv.Close()
	defer release(gate)

	res, br := sseStream(t, context.Background(), srv, "/slow", held)
	if res.StatusCode != 200 {
		t.Fatalf("status %d", res.StatusCode)
	}
	f := nextFrame(t, br)
	if f.event != "datastar-patch-elements" || !strings.Contains(f.data, `selector [data-gx-slot="`+id+`"]`) ||
		!strings.Contains(f.data, "<p>loading</p>") {
		t.Fatalf("first frame = %+v, want the pending view in the slot", f)
	}
	if f = nextFrame(t, br); f.event != "gx-pending" || f.data != "300" {
		t.Fatalf("second frame = %+v, want gx-pending with 300", f)
	}
	release(gate)
	if f = nextFrame(t, br); f.event != "datastar-patch-elements" || !strings.Contains(f.data, "slow page") || strings.Contains(f.data, "loading") {
		t.Fatalf("third frame = %+v, want the page frame", f)
	}
	if f = nextFrame(t, br); f.event != "gx-head" {
		t.Fatalf("fourth frame = %+v, want gx-head", f)
	}
	if f = nextFrame(t, br); f.event != "EOF" {
		t.Fatalf("frame after the page = %+v", f)
	}

	rec := httptest.NewRecorder()
	app.ServeHTTP(rec, httptest.NewRequest("GET", "/slow", nil))
	if body := rec.Body.String(); rec.Code != 200 || strings.Contains(body, "loading") || !strings.Contains(body, "slow page") {
		t.Fatalf("full load = %d %q", rec.Code, body)
	}
}

// TestREQ_RTE_12_PendingViewFastPage checks issue 44: a page whose loaders
// are done before the delay answers one patch frame with no pending view,
// and a prefetch never gets the pending view.
func TestREQ_RTE_12_PendingViewFastPage(t *testing.T) {
	gate := make(chan struct{})
	slow := gx.Page(func(c *gx.Ctx, in pendSlow) (int, error) {
		<-gate
		return 1, nil
	}, func(int) gx.Node { return gx.El("h1", nil, gx.Text("slow page")) }).
		Pending(func(pendSlow) gx.Node { return gx.El("p", nil, gx.Text("loading")) }, gx.PendingDelay(time.Millisecond))
	fast := gx.Page(func(c *gx.Ctx, in pendDefer) (int, error) { return 1, nil },
		func(int) gx.Node { return gx.El("h1", nil, gx.Text("fast page")) }).
		Pending(func(pendDefer) gx.Node { return gx.El("p", nil, gx.Text("loading")) }, gx.PendingDelay(10*time.Second))
	app := gx.New(gx.Config{Adapter: datastar.Adapter()})
	app.Group("/", pendLayout(), gx.Nav(gx.MorphNavigation), gx.Collect(pendHome(), slow, fast))
	held := navLayouts(t, app, "/a")
	srv := httptest.NewServer(app)
	defer srv.Close()
	defer release(gate)

	_, br := sseStream(t, context.Background(), srv, "/defer", held)
	body, _ := io.ReadAll(br)
	if strings.Contains(string(body), "loading") || strings.Contains(string(body), "gx-pending") ||
		strings.Count(string(body), "event: datastar-patch-elements") != 1 {
		t.Fatalf("fast page answer = %q, want one patch frame", body)
	}

	go func() {
		time.Sleep(100 * time.Millisecond)
		release(gate)
	}()
	_, br = sseStream(t, context.Background(), srv, "/slow", held, "Gx-Prefetch", "1")
	body, _ = io.ReadAll(br)
	if strings.Contains(string(body), "loading") || !strings.Contains(string(body), "slow page") {
		t.Fatalf("prefetch answer = %q, want the page with no pending view", body)
	}
}

// TestREQ_RTE_12_PendingViewPanic checks issue 44: a panic of a loader after
// the pending view went out answers the 500 error component in the slot,
// in the answer with the status 200.
func TestREQ_RTE_12_PendingViewPanic(t *testing.T) {
	gate := make(chan struct{})
	slow := gx.Page(func(c *gx.Ctx, in pendSlow) (int, error) {
		<-gate
		panic("loader")
	}, func(int) gx.Node { return gx.El("h1", nil, gx.Text("never")) }).
		Pending(func(pendSlow) gx.Node { return gx.El("p", nil, gx.Text("loading")) }, gx.PendingDelay(time.Millisecond))
	app := gx.New(gx.Config{Adapter: datastar.Adapter()})
	app.Errors(nil, nil, func(*gx.Ctx) gx.Node { return gx.El("p", nil, gx.Text("it broke")) })
	app.Group("/", pendLayout(), gx.Nav(gx.MorphNavigation), gx.Collect(pendHome(), slow))
	held := navLayouts(t, app, "/a")
	id, _, _ := strings.Cut(held, "=")
	log.SetOutput(io.Discard)
	defer log.SetOutput(os.Stderr)
	srv := httptest.NewServer(app)
	defer srv.Close()
	defer release(gate)

	res, br := sseStream(t, context.Background(), srv, "/slow", held)
	nextFrame(t, br)
	if f := nextFrame(t, br); f.event != "gx-pending" {
		t.Fatalf("frame = %+v, want gx-pending", f)
	}
	release(gate)
	f := nextFrame(t, br)
	if res.StatusCode != 200 || !strings.Contains(f.data, `selector [data-gx-slot="`+id+`"]`) ||
		!strings.Contains(f.data, "<p>it broke</p>") || strings.Contains(f.data, "never") {
		t.Fatalf("status %d, frame %+v, want the error component in the slot", res.StatusCode, f)
	}
}

// deferProps are the props of a page with deferred sections.
type deferProps struct {
	A, B   gx.Deferred[string]
	Cancel gx.Deferred[int]
}

// TestREQ_RTE_12_DeferredProp checks issue 44: in a morph navigation the
// page frame holds the fallback of each deferred section, in a busy
// wrapper with display: contents and an id, and the frame of each section
// follows in the same answer when its value is ready, in the order of the
// values. A client that goes away cancels the context of a deferred
// function that still runs.
func TestREQ_RTE_12_DeferredProp(t *testing.T) {
	relA, relB := make(chan struct{}), make(chan struct{})
	canceled := make(chan error, 1)
	pg := gx.Page(func(c *gx.Ctx, in pendDefer) (deferProps, error) {
		return deferProps{
			A: gx.Defer(func(c *gx.Ctx) (string, error) { <-relA; return "value a", nil }),
			B: gx.Defer(func(c *gx.Ctx) (string, error) { <-relB; return "value b", nil }),
			Cancel: gx.Defer(func(c *gx.Ctx) (int, error) {
				<-c.R.Context().Done()
				canceled <- c.R.Context().Err()
				return 0, c.R.Context().Err()
			}),
		}, nil
	}, func(p deferProps) gx.Node {
		show := func(s string) gx.Node { return gx.El("b", nil, gx.Text(s)) }
		return gx.Frag(gx.El("h1", nil, gx.Text("deferred page")),
			gx.Await(p.A, gx.El("i", nil, gx.Text("wait")), show),
			gx.Await(p.B, gx.El("i", nil, gx.Text("wait")), show),
			gx.Await(p.Cancel, gx.El("i", nil, gx.Text("wait")), func(int) gx.Node { return gx.Text("never") }))
	})
	app := gx.New(gx.Config{Adapter: datastar.Adapter()})
	app.Group("/", pendLayout(), gx.Nav(gx.MorphNavigation), gx.Collect(pendHome(), pg))
	held := navLayouts(t, app, "/a")
	srv := httptest.NewServer(app)
	defer srv.Close()
	defer release(relA)
	defer release(relB)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, br := sseStream(t, ctx, srv, "/defer", held)
	f := nextFrame(t, br)
	if f.event != "datastar-patch-elements" || !strings.Contains(f.data, "deferred page") {
		t.Fatalf("first frame = %+v, want the page frame", f)
	}
	ids := map[string]string{}
	for _, part := range strings.Split(f.data, "<gx-await ")[1:] {
		id, _, _ := strings.Cut(strings.TrimPrefix(part, `id="`), `"`)
		if !strings.Contains(part, `style="display:contents" aria-busy="true"><i>wait</i></gx-await>`) {
			t.Fatalf("section %q, want the busy fallback", part)
		}
		ids[id] = part
	}
	if len(ids) != 3 {
		t.Fatalf("page frame %q, want 3 sections with their own id", f.data)
	}
	if f = nextFrame(t, br); f.event != "gx-head" {
		t.Fatalf("second frame = %+v, want gx-head", f)
	}
	release(relB)
	f = nextFrame(t, br)
	if !strings.Contains(f.data, "<b>value b</b>") || strings.Contains(f.data, "aria-busy") {
		t.Fatalf("frame = %+v, want the section of b", f)
	}
	sel, _, _ := strings.Cut(strings.TrimPrefix(f.data, "selector #"), "\n")
	if _, ok := ids[sel]; !ok || !strings.Contains(f.data, `<gx-await id="`+sel+`" style="display:contents">`) {
		t.Fatalf("frame %q, want a selector of a section of the page frame", f.data)
	}
	release(relA)
	if f = nextFrame(t, br); !strings.Contains(f.data, "<b>value a</b>") {
		t.Fatalf("frame = %+v, want the section of a", f)
	}
	cancel()
	select {
	case err := <-canceled:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("context error %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the deferred function kept running after the client went away")
	}
}

type layoutDeferProps struct{ Badge gx.Deferred[string] }

type pageDeferProps struct{ Body gx.Deferred[string] }

// TestREQ_RTE_12_DeferredFullLoad checks issue 44: a full load and a
// navigation of the htmx adapter wait for each deferred value of the page
// and of the layout, and render it in its section with no fallback. The
// values load at the same time: each function here waits for the other to
// start.
func TestREQ_RTE_12_DeferredFullLoad(t *testing.T) {
	startedLayout, startedPage := make(chan struct{}), make(chan struct{})
	open := func(c chan struct{}) {
		select {
		case <-c:
		default:
			close(c)
		}
	}
	wait := func(c chan struct{}) error {
		select {
		case <-c:
			return nil
		case <-time.After(10 * time.Second):
			return errors.New("the other value did not start")
		}
	}
	build := func(adapter gx.Adapter) *gx.App {
		layout := gx.Layout(func(c *gx.Ctx) (layoutDeferProps, error) {
			return layoutDeferProps{Badge: gx.Defer(func(c *gx.Ctx) (string, error) {
				open(startedLayout)
				return "badge", wait(startedPage)
			})}, nil
		}, func(p layoutDeferProps, children gx.Node) gx.Node {
			return gx.El("main", nil, gx.Await(p.Badge, gx.Text("..."), func(s string) gx.Node { return gx.El("em", nil, gx.Text(s)) }), children)
		})
		pg := gx.Page(func(c *gx.Ctx, in pendDefer) (pageDeferProps, error) {
			return pageDeferProps{Body: gx.Defer(func(c *gx.Ctx) (string, error) {
				open(startedPage)
				return "body", wait(startedLayout)
			})}, nil
		}, func(p pageDeferProps) gx.Node {
			return gx.Await(p.Body, gx.Text("..."), func(s string) gx.Node { return gx.El("b", nil, gx.Text(s)) })
		})
		app := gx.New(gx.Config{Adapter: adapter})
		app.Group("/", layout, gx.Nav(gx.MorphNavigation), gx.Collect(pendHome(), pg))
		return app
	}
	app := build(datastar.Adapter())
	rec := httptest.NewRecorder()
	app.ServeHTTP(rec, httptest.NewRequest("GET", "/defer", nil))
	body := rec.Body.String()
	if rec.Code != 200 || !strings.Contains(body, `style="display:contents"><em>badge</em></gx-await>`) ||
		!strings.Contains(body, `style="display:contents"><b>body</b></gx-await>`) || strings.Contains(body, "aria-busy") ||
		rec.Header().Get("ETag") == "" {
		t.Fatalf("full load = %d %q, ETag %q", rec.Code, body, rec.Header().Get("ETag"))
	}

	// The navigation keeps the layout, so only the value of the page
	// loads: it does not wait for the layout.
	app = build(htmx.Adapter())
	held := navLayouts(t, app, "/a")
	rec = navigate(app, "/defer", held)
	if body := rec.Body.String(); !strings.Contains(body, "<b>body</b>") || strings.Contains(body, "aria-busy") {
		t.Fatalf("htmx navigation = %d %q", rec.Code, body)
	}
}

type errorDeferProps struct{ Missing, Broken gx.Deferred[string] }

// TestREQ_RTE_12_DeferredError checks issue 44: an error of a deferred
// value shows the error component of its status in its section only, in a
// morph navigation and in a full load. The rest of the page stays, and the
// status is 200.
func TestREQ_RTE_12_DeferredError(t *testing.T) {
	pg := gx.Page(func(c *gx.Ctx, in pendDefer) (errorDeferProps, error) {
		return errorDeferProps{
			Missing: gx.Defer(func(c *gx.Ctx) (string, error) { return "", gx.NotFound() }),
			Broken:  gx.Defer(func(c *gx.Ctx) (string, error) { return "", errors.New("db down") }),
		}, nil
	}, func(p errorDeferProps) gx.Node {
		show := func(s string) gx.Node { return gx.Text(s) }
		return gx.Frag(gx.El("h1", nil, gx.Text("the page stays")),
			gx.Await(p.Missing, gx.Text("..."), show), gx.Await(p.Broken, gx.Text("..."), show))
	})
	app := gx.New(gx.Config{Adapter: datastar.Adapter()})
	app.Errors(func(*gx.Ctx) gx.Node { return gx.El("p", nil, gx.Text("not here")) }, nil,
		func(*gx.Ctx) gx.Node { return gx.El("p", nil, gx.Text("it broke")) })
	app.Group("/", pendLayout(), gx.Nav(gx.MorphNavigation), gx.Collect(pendHome(), pg))
	held := navLayouts(t, app, "/a")
	log.SetOutput(io.Discard)
	defer log.SetOutput(os.Stderr)

	rec := httptest.NewRecorder()
	app.ServeHTTP(rec, httptest.NewRequest("GET", "/defer", nil))
	body := rec.Body.String()
	if rec.Code != 200 || !strings.Contains(body, "the page stays") ||
		!strings.Contains(body, `style="display:contents"><p>not here</p></gx-await>`) ||
		!strings.Contains(body, `style="display:contents"><p>it broke</p></gx-await>`) {
		t.Fatalf("full load = %d %q", rec.Code, body)
	}

	srv := httptest.NewServer(app)
	defer srv.Close()
	res, br := sseStream(t, context.Background(), srv, "/defer", held)
	all, _ := io.ReadAll(br)
	got := string(all)
	if res.StatusCode != 200 || !strings.Contains(got, "the page stays") ||
		!strings.Contains(got, `style="display:contents"><p>not here</p></gx-await>`) ||
		!strings.Contains(got, `style="display:contents"><p>it broke</p></gx-await>`) {
		t.Fatalf("navigation = %d %q", res.StatusCode, got)
	}
}
