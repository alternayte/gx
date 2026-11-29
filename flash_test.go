package gx_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/alternayte/gx"
	"github.com/alternayte/gx/registry/toast"
)

type flashPageRoute struct{}

func (flashPageRoute) Pattern() string          { return "GET /next" }
func (flashPageRoute) Bind(*http.Request) error { return nil }

// flashCookieOf returns the gx_flash cookie that an answer sets, or nil.
func flashCookieOf(rec *httptest.ResponseRecorder) *http.Cookie {
	for _, c := range rec.Result().Cookies() {
		if c.Name == "gx_flash" {
			return c
		}
	}
	return nil
}

// TestREQ_ACT_01_FlashToastAfterRedirect checks a toast that a handler
// queues with a redirect: the answer sets the signed gx_flash cookie and
// sends the redirect with no toast, and the next page renders the toast in
// gx.Toaster and clears the cookie. A reload shows no toast, and a forged
// cookie shows none.
func TestREQ_ACT_01_FlashToastAfterRedirect(t *testing.T) {
	a := &fakeAdapter{}
	app := gx.New(gx.Config{Adapter: a, Secret: []byte("flash-test-secret")})
	act := gx.Action(func(c *gx.Ctx, in actRoute) error {
		c.Toast("Saved", gx.ToastSuccess)
		return c.Redirect(gx.URL("/next"))
	})
	page := gx.Page(func(*gx.Ctx, flashPageRoute) (struct{}, error) { return struct{}{}, nil },
		func(struct{}) gx.Node { return gx.El("main", nil, gx.Text("next"), gx.Toaster()) })
	app.Group("/", gx.Collect(act, page))

	req := httptest.NewRequest("POST", "/act", nil)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("Datastar-Request", "true")
	rec := httptest.NewRecorder()
	app.ServeHTTP(rec, req)
	c := flashCookieOf(rec)
	if c == nil || !c.HttpOnly || c.SameSite != http.SameSiteLaxMode || c.MaxAge != 10 || c.Path != "/" {
		t.Fatalf("action answer cookie = %+v, want gx_flash, HttpOnly, SameSite=Lax, Max-Age 10, Path /", c)
	}
	if len(a.res.Patches) != 1 {
		t.Fatalf("action answer patches = %#v, want the redirect only", a.res.Patches)
	}
	if _, ok := a.res.Patches[0].(gx.RedirectPatch); !ok {
		t.Fatalf("action answer patch = %#v, want the redirect", a.res.Patches[0])
	}

	get := func(cookie string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", "/next", nil)
		if cookie != "" {
			req.AddCookie(&http.Cookie{Name: "gx_flash", Value: cookie})
		}
		rec := httptest.NewRecorder()
		app.ServeHTTP(rec, req)
		return rec
	}
	next := get(c.Value)
	body := next.Body.String()
	if !strings.Contains(body, `data-kind="success"`) || !strings.Contains(body, "Saved") {
		t.Fatalf("next page lacks the toast:\n%s", body)
	}
	if cleared := flashCookieOf(next); cleared == nil || cleared.MaxAge >= 0 {
		t.Fatalf("next page cookie = %+v, want gx_flash cleared", cleared)
	}
	if tag := next.Header().Get("ETag"); tag != "" {
		t.Fatalf("a page with a flash has the ETag %s, want none", tag)
	}
	if body := get("").Body.String(); strings.Contains(body, "Saved") {
		t.Fatalf("a reload shows the toast:\n%s", body)
	}

	// A cookie with a changed payload, a changed signature or no
	// signature shows nothing, and the page clears it.
	parts := strings.Split(c.Value, ".")
	for name, forged := range map[string]string{
		"payload":   "W3siVGV4dCI6IkZvcmdlZCJ9XQ" + "." + parts[1] + "." + parts[2],
		"signature": parts[0] + "." + parts[1] + "." + strings.Repeat("A", len(parts[2])),
		"unsigned":  parts[0],
	} {
		rec := get(forged)
		if body := rec.Body.String(); strings.Contains(body, `data-gx-toast=""`) {
			t.Errorf("%s: a forged cookie shows a toast:\n%s", name, body)
		}
		if cleared := flashCookieOf(rec); cleared == nil || cleared.MaxAge >= 0 {
			t.Errorf("%s: cookie = %+v, want gx_flash cleared", name, cleared)
		}
	}
}

// TestREQ_ACT_01_FlashKeptOverARedirectHop checks that only a page that
// shows the flash clears it: the 302 of a middleware (text/html, as
// http.Redirect writes it), an error page and a page with no toaster keep
// the cookie, so the toast shows on the page at the end of the hop.
func TestREQ_ACT_01_FlashKeptOverARedirectHop(t *testing.T) {
	app := gx.New(gx.Config{Adapter: &fakeAdapter{}, Secret: []byte("flash-test-secret")})
	act := gx.Action(func(c *gx.Ctx, in actRoute) error {
		c.Toast("Saved", gx.ToastSuccess)
		return c.Redirect(gx.URL("/next"))
	})
	hop := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Query().Get("hop") {
			case "redirect":
				http.Redirect(w, r, "/next", http.StatusFound)
			case "plain":
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				_, _ = w.Write([]byte("<p>no toaster</p>"))
			default:
				next.ServeHTTP(w, r)
			}
		})
	}
	page := gx.Page(func(c *gx.Ctx, _ flashPageRoute) (struct{}, error) {
		if c.R.URL.Query().Get("hop") == "fail" {
			return struct{}{}, errors.New("broken")
		}
		return struct{}{}, nil
	}, func(struct{}) gx.Node { return gx.El("main", nil, gx.Text("next"), gx.Toaster()) })
	app.Errors(nil, nil, func(*gx.Ctx) gx.Node { return gx.El("main", nil, gx.Text("error"), gx.Toaster()) })
	app.Group("/", act, hop, page)

	req := httptest.NewRequest("POST", "/act", nil)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("Datastar-Request", "true")
	rec := httptest.NewRecorder()
	app.ServeHTTP(rec, req)
	c := flashCookieOf(rec)
	if c == nil {
		t.Fatal("the action answer sets no gx_flash cookie")
	}
	get := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", path, nil)
		req.AddCookie(&http.Cookie{Name: "gx_flash", Value: c.Value})
		rec := httptest.NewRecorder()
		app.ServeHTTP(rec, req)
		return rec
	}
	for _, path := range []string{"/next?hop=redirect", "/next?hop=plain", "/next?hop=fail"} {
		rec := get(path)
		if path == "/next?hop=redirect" && (rec.Code != http.StatusFound || !strings.Contains(rec.Header().Get("Content-Type"), "text/html")) {
			t.Fatalf("%s = %d, %q, want a 302 with text/html", path, rec.Code, rec.Header().Get("Content-Type"))
		}
		if cleared := flashCookieOf(rec); cleared != nil {
			t.Errorf("%s (status %d) clears the flash: %+v", path, rec.Code, cleared)
		}
	}
	next := get("/next")
	if body := next.Body.String(); !strings.Contains(body, "Saved") {
		t.Fatalf("the page at the end of the hop lacks the toast:\n%s", body)
	}
	if cleared := flashCookieOf(next); cleared == nil || cleared.MaxAge >= 0 {
		t.Fatalf("the page that shows the toast: cookie = %+v, want gx_flash cleared", cleared)
	}
}

// TestREQ_FRM_05_FlashToastAfterNoJSRedirect checks a form with no JS: the
// 303 of a handler that queues a toast with its redirect carries the flash
// cookie too.
func TestREQ_FRM_05_FlashToastAfterNoJSRedirect(t *testing.T) {
	app := gx.New(gx.Config{Adapter: &fakeAdapter{}})
	form := gx.Form(func(c *gx.Ctx, in *signupInStub) error {
		c.Toast("Welcome")
		return c.Redirect(gx.URL("/next"))
	}, signupViewStub)
	app.Group("/", gx.Collect(form))
	req := httptest.NewRequest("POST", "/signup", strings.NewReader("email=a%40example.com&age=30"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	rec := httptest.NewRecorder()
	app.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/next" {
		t.Fatalf("no-JS submit = %d to %q, want 303 to /next", rec.Code, rec.Header().Get("Location"))
	}
	if c := flashCookieOf(rec); c == nil || c.Value == "" {
		t.Fatalf("no-JS submit sets no gx_flash cookie")
	}
}

// TestREQ_ACT_01_FlashToastInRegistryToaster checks that the registry
// toaster shows the toasts of a flash, as gx.Toaster does: both render
// gx.FlashToasts. Most apps use the registry toaster.
func TestREQ_ACT_01_FlashToastInRegistryToaster(t *testing.T) {
	a := &fakeAdapter{}
	app := gx.New(gx.Config{Adapter: a})
	act := gx.Action(func(c *gx.Ctx, in actRoute) error {
		c.Toast("Saved", gx.ToastSuccess)
		return c.Redirect(gx.URL("/next"))
	})
	page := gx.Page(func(*gx.Ctx, flashPageRoute) (struct{}, error) { return struct{}{}, nil },
		func(struct{}) gx.Node { return gx.El("main", nil, toast.Toaster(toast.ToasterProps{})) })
	app.Group("/", gx.Collect(act, page))
	req := httptest.NewRequest("POST", "/act", nil)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("Datastar-Request", "true")
	rec := httptest.NewRecorder()
	app.ServeHTTP(rec, req)
	c := flashCookieOf(rec)
	if c == nil {
		t.Fatal("the action answer sets no gx_flash cookie")
	}
	next := httptest.NewRequest("GET", "/next", nil)
	next.AddCookie(c)
	page2 := httptest.NewRecorder()
	app.ServeHTTP(page2, next)
	body := page2.Body.String()
	at := strings.Index(body, `id="gx-toaster"`)
	if at < 0 || !strings.Contains(body[at:], `data-kind="success"`) || !strings.Contains(body[at:], "Saved") {
		t.Fatalf("the registry toaster lacks the toast of the flash:\n%s", body)
	}
}
