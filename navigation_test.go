package gx_test

import (
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/alternayte/gx"
)

type navPage struct{}

func (navPage) Pattern() string          { return "GET /a" }
func (navPage) Bind(*http.Request) error { return nil }

// TestREQ_RTE_12_LayoutFallback checks that a request whose layout chain the
// client does not share falls back to a full load (REQ-RTE-12).
func TestREQ_RTE_12_LayoutFallback(t *testing.T) {
	layout := gx.Layout(
		func(c *gx.Ctx) (struct{}, error) { return struct{}{}, nil },
		func(_ struct{}, children gx.Node) gx.Node {
			return gx.El("main", nil, children)
		})
	pg := gx.Page(func(c *gx.Ctx, in navPage) (int, error) { return 1, nil },
		func(int) gx.Node { return gx.El("h1", nil, gx.Text("a")) })
	a := &fakeAdapter{}
	app := gx.New(gx.Config{Adapter: a})
	app.Group("/", layout, gx.Nav(gx.MorphNavigation), gx.Collect(pg))

	// A plain request renders the full page with a layout slot.
	rec := httptest.NewRecorder()
	app.ServeHTTP(rec, httptest.NewRequest("GET", "/a", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "data-gx-slot=") {
		t.Fatalf("full page = %d %q", rec.Code, rec.Body.String())
	}

	// A navigation request with no shared layout answers a full load.
	req := httptest.NewRequest("GET", "/a", nil)
	req.Header.Set("Gx-Nav", "1")
	req.Header.Set("Gx-Layouts", "other.go:1")
	rec = httptest.NewRecorder()
	app.ServeHTTP(rec, req)
	if rec.Code != 200 || rec.Header().Get("Gx-Nav") != "full" {
		t.Fatalf("fallback = %d header %q, want Gx-Nav: full", rec.Code, rec.Header().Get("Gx-Nav"))
	}
}

// TestREQ_RTE_12_NavOptionsOnSlot checks that the options of gx.Nav reach
// the browser as data attributes on the layout slot, and that an option
// with FullNavigation panics (REQ-RTE-12).
func TestREQ_RTE_12_NavOptionsOnSlot(t *testing.T) {
	layout := gx.Layout(
		func(c *gx.Ctx) (struct{}, error) { return struct{}{}, nil },
		func(_ struct{}, children gx.Node) gx.Node { return gx.El("main", nil, children) })
	slot := func(opts ...any) string {
		pg := gx.Page(func(c *gx.Ctx, in navPage) (int, error) { return 1, nil },
			func(int) gx.Node { return gx.El("h1", nil, gx.Text("a")) })
		app := gx.New(gx.Config{Adapter: &fakeAdapter{}})
		app.Group("/", append(append([]any{layout}, opts...), gx.Collect(pg))...)
		rec := httptest.NewRecorder()
		app.ServeHTTP(rec, httptest.NewRequest("GET", "/a", nil))
		body := rec.Body.String()
		start := strings.Index(body, "<div data-gx-slot=")
		if start < 0 {
			t.Fatalf("no layout slot:\n%s", body)
		}
		return body[start : start+strings.Index(body[start:], ">")+1]
	}
	tests := []struct {
		opts []any
		want []string
		not  []string
	}{
		{[]any{gx.Nav(gx.MorphNavigation)}, nil, []string{"data-gx-keep-focus", "data-gx-prefetch"}},
		{[]any{gx.Nav(gx.MorphNavigation, gx.KeepFocus)}, []string{"data-gx-keep-focus"}, []string{"data-gx-prefetch"}},
		{[]any{gx.Nav(gx.MorphNavigation, gx.Prefetch(gx.PrefetchHover))}, []string{`data-gx-prefetch="hover"`}, []string{"data-gx-keep-focus"}},
		{[]any{gx.Nav(gx.MorphNavigation, gx.KeepFocus, gx.Prefetch(gx.PrefetchViewport))}, []string{"data-gx-keep-focus", `data-gx-prefetch="viewport"`}, nil},
		{[]any{gx.Nav(gx.MorphNavigation, gx.Prefetch(gx.PrefetchNone))}, nil, []string{"data-gx-prefetch"}},
	}
	for _, tt := range tests {
		got := slot(tt.opts...)
		for _, w := range tt.want {
			if !strings.Contains(got, w) {
				t.Errorf("slot %s lacks %s", got, w)
			}
		}
		for _, n := range tt.not {
			if strings.Contains(got, n) {
				t.Errorf("slot %s has %s", got, n)
			}
		}
	}
	defer func() {
		if recover() == nil {
			t.Error("gx.Nav(gx.FullNavigation, gx.KeepFocus) did not panic")
		}
	}()
	gx.Nav(gx.FullNavigation, gx.KeepFocus)
}

type navPageB struct{}

func (navPageB) Pattern() string          { return "GET /b" }
func (navPageB) Bind(*http.Request) error { return nil }

type navMissing struct{}

func (navMissing) Pattern() string          { return "GET /missing" }
func (navMissing) Bind(*http.Request) error { return nil }

// navLayoutApp is an app with one layout whose loader reads *flag. The
// layout has an active link and a script, so its render holds the request
// URI and the CSP nonce. The page of /a counts its loads.
func navLayoutApp(flag *string, loads *int, a gx.Adapter, errors ...func(*gx.Ctx) gx.Node) *gx.App {
	layout := gx.Layout(
		func(c *gx.Ctx) (string, error) { return *flag, nil },
		func(f string, children gx.Node) gx.Node {
			return gx.El("div", nil,
				gx.El("header", nil, gx.Text(f),
					gx.El("a", gx.Attrs{{Key: "href", Value: "/a", Active: "page"}}, gx.Text("A")),
					gx.El("script", nil, gx.Raw("1"))),
				gx.El("main", nil, children))
		})
	pa := gx.Page(func(c *gx.Ctx, in navPage) (int, error) {
		*loads++
		return 1, nil
	}, func(int) gx.Node { return gx.El("h1", nil, gx.Text("a")) })
	pb := gx.Page(func(c *gx.Ctx, in navPageB) (int, error) { return 2, nil },
		func(int) gx.Node { return gx.El("h1", nil, gx.Text("b")) })
	missing := gx.Page(func(c *gx.Ctx, in navMissing) (int, error) { return 0, gx.NotFound() },
		func(int) gx.Node { return gx.El("h1", nil, gx.Text("never")) })
	app := gx.New(gx.Config{Adapter: a})
	if len(errors) > 0 {
		app.Errors(errors[0], nil, nil)
	}
	app.Group("/", gx.CSP(gx.CSPOptions{}), layout, gx.Nav(gx.MorphNavigation), gx.Collect(pa, pb, missing))
	return app
}

// navLayouts returns the Gx-Layouts value of a full page: "id=hash" for each
// slot, as runtime/js/nav.ts sends it.
func navLayouts(t *testing.T, app http.Handler, path string) string {
	t.Helper()
	rec := httptest.NewRecorder()
	app.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
	body := rec.Body.String()
	_, rest, ok := strings.Cut(body, `data-gx-slot="`)
	if !ok {
		t.Fatalf("no slot:\n%s", body)
	}
	id, rest, _ := strings.Cut(rest, `"`)
	_, rest, ok = strings.Cut(rest, `data-gx-layout-hash="`)
	if !ok {
		t.Fatalf("the slot has no layout hash:\n%s", body)
	}
	hash, _, _ := strings.Cut(rest, `"`)
	return id + "=" + hash
}

func navigate(app http.Handler, path, layouts string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("GET", path, nil)
	req.Header.Set("Gx-Nav", "1")
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("Gx-Layouts", layouts)
	rec := httptest.NewRecorder()
	app.ServeHTTP(rec, req)
	return rec
}

// TestREQ_RTE_12_FreshLayouts checks issue 36: the slot of a layout carries
// the hash of the layout with no slot. Equal layout data gives a slot patch
// on each request, also with a new CSP nonce and a different active link.
// Changed data gives one morph of the body with the full tree.
func TestREQ_RTE_12_FreshLayouts(t *testing.T) {
	flag, loads := "on", 0
	a := &fakeAdapter{}
	app := navLayoutApp(&flag, &loads, a)
	held := navLayouts(t, app, "/a")
	if other := navLayouts(t, app, "/b"); other != held {
		t.Fatalf("the hash of one layout differs between two pages: %s and %s", held, other)
	}
	id, _, _ := strings.Cut(held, "=")
	for i := 0; i < 2; i++ {
		navigate(app, "/b", held)
		if len(a.res.Patches) != 1 {
			t.Fatalf("patches = %d, want 1", len(a.res.Patches))
		}
		p := a.res.Patches[0].(gx.ElementPatch)
		if want := `[data-gx-slot="` + id + `"]`; p.Target != want {
			t.Fatalf("equal layout data: target %q, want the slot %q", p.Target, want)
		}
		if out := gx.String(p.Node); strings.Contains(out, "<header") || !strings.Contains(out, ">b</h1>") {
			t.Fatalf("the slot patch = %s", out)
		}
	}
	// The browser of an earlier build sends no hash.
	navigate(app, "/b", id)
	if p := a.res.Patches[0].(gx.ElementPatch); p.Target != "body" {
		t.Errorf("no hash: target %q, want body", p.Target)
	}
	flag = "off"
	navigate(app, "/b", held)
	p := a.res.Patches[0].(gx.ElementPatch)
	out := gx.String(p.Node)
	if p.Target != "body" || p.Mode != gx.ModeInner || !strings.Contains(out, "<header>off") || !strings.Contains(out, ">b</h1>") {
		t.Fatalf("changed layout data: %q %v %s, want a morph of the body with the full tree", p.Target, p.Mode, out)
	}
	if !strings.Contains(out, `data-gx-layout-hash="`) || strings.Contains(out, held) {
		t.Errorf("the full tree does not carry the new hash: %s", out)
	}
}

// TestREQ_RTE_12_NoSharedLayoutAnswersNoBody checks issue 29: a navigation to
// a page with no shared layout answers Gx-Nav: full with no body, and no
// loader runs. The runtime loads the page one time.
func TestREQ_RTE_12_NoSharedLayoutAnswersNoBody(t *testing.T) {
	flag, loads := "on", 0
	app := navLayoutApp(&flag, &loads, &fakeAdapter{})
	rec := navigate(app, "/a", "other.go:1=x")
	if rec.Header().Get("Gx-Nav") != "full" || rec.Body.Len() != 0 || loads != 0 {
		t.Fatalf("Gx-Nav %q, body %q, loads %d: want full, no body, no load", rec.Header().Get("Gx-Nav"), rec.Body.String(), loads)
	}
}

// TestREQ_RTE_12_ErrorIntoSlot checks issue 29: the error component of a
// loader error goes into the slot as a patch with the status of the error,
// and the layout stays. With no error component the answer is the plain
// status.
func TestREQ_RTE_12_ErrorIntoSlot(t *testing.T) {
	flag, loads := "on", 0
	a := &fakeAdapter{}
	app := navLayoutApp(&flag, &loads, a)
	held := navLayouts(t, app, "/a")
	rec := navigate(app, "/missing", held)
	if a.responded || rec.Code != http.StatusNotFound {
		t.Fatalf("no error component: responded %v, status %d", a.responded, rec.Code)
	}
	app = navLayoutApp(&flag, &loads, a, func(*gx.Ctx) gx.Node { return gx.El("p", nil, gx.Text("no such page")) })
	rec = navigate(app, "/missing", held)
	if !a.responded || rec.Code != http.StatusNotFound || a.res.Status != http.StatusNotFound {
		t.Fatalf("responded %v, status %d", a.responded, rec.Code)
	}
	id, _, _ := strings.Cut(held, "=")
	p := a.res.Patches[0].(gx.ElementPatch)
	if p.Target != `[data-gx-slot="`+id+`"]` || gx.String(p.Node) != "<p>no such page</p>" || !a.res.Navigate {
		t.Fatalf("patch %q %s, want the error component in the slot", p.Target, gx.String(p.Node))
	}
}

// cacheAdapter sets its own Cache-Control, as the Datastar SDK does.
type cacheAdapter struct{ fakeAdapter }

func (c *cacheAdapter) Respond(w http.ResponseWriter, r *http.Request, res *gx.Response) error {
	w.Header().Set("Cache-Control", "no-cache")
	return c.fakeAdapter.Respond(w, r, res)
}

// TestREQ_RTE_12_NoStoreStays checks issue 28: Cache-Control: no-store of a
// loader stays on the answer of a navigation, over the header of the
// adapter, and the page of a full load carries the meta element that the
// runtime reads. The runtime then keeps no copy of the page.
func TestREQ_RTE_12_NoStoreStays(t *testing.T) {
	layout := gx.Layout(func(c *gx.Ctx) (struct{}, error) { return struct{}{}, nil },
		func(_ struct{}, children gx.Node) gx.Node { return gx.El("main", nil, children) })
	pa := gx.Page(func(c *gx.Ctx, in navPage) (int, error) {
		c.W.Header().Set("Cache-Control", "no-store")
		return 1, nil
	}, func(int) gx.Node { return gx.El("h1", nil, gx.Text("a")) })
	pb := gx.Page(func(c *gx.Ctx, in navPageB) (int, error) { return 2, nil },
		func(int) gx.Node { return gx.El("h1", nil, gx.Text("b")) })
	app := gx.New(gx.Config{Adapter: &cacheAdapter{}})
	app.Group("/", layout, gx.Nav(gx.MorphNavigation), gx.Collect(pa, pb))
	held := navLayouts(t, app, "/b")
	if rec := navigate(app, "/a", held); rec.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", rec.Header().Get("Cache-Control"))
	}
	if rec := navigate(app, "/b", held); rec.Header().Get("Cache-Control") != "no-cache" {
		t.Errorf("Cache-Control = %q, want the no-cache of the adapter", rec.Header().Get("Cache-Control"))
	}
	for path, want := range map[string]bool{"/a": true, "/b": false} {
		rec := httptest.NewRecorder()
		app.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		if got := strings.Contains(rec.Body.String(), `<meta name="gx-no-store">`); got != want {
			t.Errorf("%s: meta gx-no-store %v, want %v", path, got, want)
		}
	}
}

// streamAdapter writes the header of its answer and then renders each patch,
// as the Datastar SDK does.
type streamAdapter struct{ fakeAdapter }

func (s *streamAdapter) Respond(w http.ResponseWriter, r *http.Request, res *gx.Response) error {
	s.responded, s.res = true, res
	status := res.Status
	if status == 0 {
		status = http.StatusOK
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(status)
	for _, p := range res.Patches {
		if e, ok := p.(gx.ElementPatch); ok {
			_, _ = io.WriteString(w, "patch "+e.Target+" "+gx.StringRequest(r, e.Node)+"\n")
		}
	}
	return nil
}

type navCrash struct{}

func (navCrash) Pattern() string          { return "GET /crash" }
func (navCrash) Bind(*http.Request) error { return nil }

type navCrashView struct{}

func (navCrashView) Pattern() string          { return "GET /crashview" }
func (navCrashView) Bind(*http.Request) error { return nil }

// TestREQ_RTE_12_PanicIntoSlot checks that a panic of a loader or a view of
// a morph navigation answers the 500 error component in the slot, with the
// status 500 and no part of the broken page, as an error of a loader does.
// The runtime then sends no second request (REQ-RTE-10, REQ-RTE-12).
func TestREQ_RTE_12_PanicIntoSlot(t *testing.T) {
	layout := gx.Layout(func(c *gx.Ctx) (struct{}, error) { return struct{}{}, nil },
		func(_ struct{}, children gx.Node) gx.Node { return gx.El("main", nil, children) })
	pa := gx.Page(func(c *gx.Ctx, in navPage) (int, error) { return 1, nil },
		func(int) gx.Node { return gx.El("h1", nil, gx.Text("a")) })
	crash := gx.Page(func(c *gx.Ctx, in navCrash) (int, error) { panic("loader") },
		func(int) gx.Node { return gx.El("h1", nil, gx.Text("never")) })
	crashView := gx.Page(func(c *gx.Ctx, in navCrashView) (int, error) { return 1, nil },
		func(int) gx.Node { panic("view") })
	a := &streamAdapter{}
	app := gx.New(gx.Config{Adapter: a})
	app.Errors(nil, nil, func(*gx.Ctx) gx.Node { return gx.El("p", nil, gx.Text("it broke")) })
	app.Group("/", layout, gx.Nav(gx.MorphNavigation), gx.Collect(pa, crash, crashView))
	held := navLayouts(t, app, "/a")
	id, _, _ := strings.Cut(held, "=")
	log.SetOutput(io.Discard)
	defer log.SetOutput(os.Stderr)
	for _, path := range []string{"/crash", "/crashview"} {
		rec := navigate(app, path, held)
		body := rec.Body.String()
		want := `patch [data-gx-slot="` + id + `"] <p>it broke</p>`
		if rec.Code != http.StatusInternalServerError || !strings.Contains(body, want) || strings.Contains(body, "never") {
			t.Errorf("%s: status %d, body %q, want 500 and %q", path, rec.Code, body, want)
		}
	}
}
