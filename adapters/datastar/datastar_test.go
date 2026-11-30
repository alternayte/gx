package datastar_test

import (
	"crypto/sha256"
	"encoding/hex"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/alternayte/gx"
	"github.com/alternayte/gx/adapters/datastar"
)

// actRoute is a hand-written action input for the adapter contract tests.
type actRoute struct{}

func (actRoute) Pattern() string          { return "POST /act" }
func (actRoute) Bind(*http.Request) error { return nil }

func serve(t *testing.T, h gx.Handler, req *http.Request) *httptest.ResponseRecorder {
	t.Helper()
	app := gx.New(gx.Config{Adapter: datastar.Adapter()})
	app.Group("/", gx.Collect(h))
	req.Header.Set("Datastar-Request", "true")
	rec := httptest.NewRecorder()
	app.ServeHTTP(rec, req)
	return rec
}

// TestREQ_PLG_04_DatastarWire checks the public hook reaches the wire format
// of the pinned browser runtime.
func TestREQ_PLG_04_DatastarWire(t *testing.T) {
	h := gx.Action(func(c *gx.Ctx, in actRoute) error {
		return c.Patch(gx.El("span", gx.Attrs{{Key: "id", Value: "count"}}, gx.Text("2")))
	})
	rec := serve(t, h, httptest.NewRequest("POST", "/act", nil))
	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body %q", rec.Code, body)
	}
	if !strings.Contains(body, "event: datastar-patch-elements") {
		t.Fatalf("SSE body lacks the element event:\n%s", body)
	}
	if !strings.Contains(body, "selector #count") {
		t.Fatalf("SSE body lacks the selector:\n%s", body)
	}
	if !strings.Contains(body, `<span id="count">2</span>`) {
		t.Fatalf("SSE body lacks the patch HTML:\n%s", body)
	}
	if strings.Contains(body, "mode append") {
		t.Fatalf("a morph patch must not set append mode:\n%s", body)
	}
}

// TestREQ_PLG_04_Invoke pins the client call of an action: the adapter owns
// the Datastar syntax. The header Gx-Action marks the call as one that Gx
// wrote (REQ-ACT-09).
func TestREQ_PLG_04_Invoke(t *testing.T) {
	a := datastar.Adapter()
	cases := []struct {
		method, scope, want string
	}{
		{"POST", "", `@post('/cart/add', {headers: {'Gx-Action': '1'}})`},
		{"POST", "cart.Cart.alpha", `@post('/cart/add', {headers: {'Gx-Action': '1', 'Gx-Scope': 'cart.Cart.alpha'}})`},
		{"GET", "", `@get('/cart/add', {headers: {'Gx-Action': '1'}})`},
		{"PUT", "", `@put('/cart/add', {headers: {'Gx-Action': '1'}})`},
		{"PATCH", "", `@patch('/cart/add', {headers: {'Gx-Action': '1'}})`},
		{"DELETE", "", `@delete('/cart/add', {headers: {'Gx-Action': '1'}})`},
	}
	for _, tt := range cases {
		got := a.Invoke(tt.method, "/cart/add", tt.scope)
		if got.Key != "data-on:click" || got.Value != tt.want {
			t.Fatalf("Invoke(%s, scope %q) = %s=%q, want data-on:click=%q", tt.method, tt.scope, got.Key, got.Value, tt.want)
		}
	}
	if got := a.Invoke("OPTIONS", "/cart/add", ""); got != (gx.Attr{}) {
		t.Fatalf("Invoke(OPTIONS) = %+v, want the zero Attr", got)
	}
}

// TestREQ_ACT_02_InvokeRendersTheSameBytes checks that an on: attribute
// built with gx.Invoke renders the bytes of the literal string it replaces.
func TestREQ_ACT_02_InvokeRendersTheSameBytes(t *testing.T) {
	old := gx.AdapterOf(nil)
	defer gx.SetAdapter(old)
	gx.SetAdapter(datastar.Adapter())
	scope := gx.ScopeString("cart.Cart", "alpha")
	button := func(value string) string {
		return gx.String(gx.El("button", gx.Attrs{{Key: "data-on:click", Value: value}}, gx.Text("Add")))
	}
	if got, want := button(gx.Invoke("POST", "/cart/add", scope).Value), button("@post('/cart/add', {headers: {'Gx-Action': '1', 'Gx-Scope': '"+scope+"'}})"); got != want {
		t.Fatalf("scoped action:\n got %s\nwant %s", got, want)
	}
	if got, want := button("$cart.qty = 2; "+gx.Invoke("GET", "/lazy", "").Value), button("$cart.qty = 2; @get('/lazy', {headers: {'Gx-Action': '1'}})"); got != want {
		t.Fatalf("action in a statement list:\n got %s\nwant %s", got, want)
	}
}

// TestREQ_PLG_04_SignalScope checks the invoking scope nests the signals.
func TestREQ_PLG_04_SignalScope(t *testing.T) {
	h := gx.Action(func(c *gx.Ctx, in actRoute) error {
		return c.SetSignals(map[string]int{"qty": 2})
	})
	req := httptest.NewRequest("POST", "/act", nil)
	req.Header.Set("Gx-Scope", "cart.42")
	rec := serve(t, h, req)
	body := rec.Body.String()
	if !strings.Contains(body, "event: datastar-patch-signals") {
		t.Fatalf("SSE body lacks the signal event:\n%s", body)
	}
	if !strings.Contains(body, `signals {"cart":{"42":{"qty":2}}}`) {
		t.Fatalf("SSE body lacks the nested signal scope:\n%s", body)
	}
}

// TestREQ_ACT_04_DatastarModes checks every patch mode reaches the wire
// (REQ-ACT-04, contract test per adapter).
func TestREQ_ACT_04_DatastarModes(t *testing.T) {
	cases := []struct {
		name string
		arg  gx.Node
		want string
	}{
		{"default", nil, ""},
		{"append", gx.Append, "mode append"},
		{"prepend", gx.Prepend, "mode prepend"},
		{"replace", gx.Replace, "mode replace"},
		{"remove", gx.Remove, "mode remove"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := gx.Action(func(ctx *gx.Ctx, in actRoute) error {
				node := gx.El("span", gx.Attrs{{Key: "id", Value: "count"}}, gx.Text("2"))
				if c.arg == nil {
					return ctx.Patch(node)
				}
				return ctx.Patch(c.arg, node)
			})
			rec := serve(t, h, httptest.NewRequest("POST", "/act", nil))
			body := rec.Body.String()
			if c.want == "" {
				if strings.Contains(body, "mode ") {
					t.Fatalf("default mode must morph:\n%s", body)
				}
				return
			}
			if !strings.Contains(body, c.want) {
				t.Fatalf("SSE body lacks %q:\n%s", c.want, body)
			}
		})
	}
}

// TestREQ_REG_11_DatastarToast checks the wire form of a toast: one append
// into the toaster region, rendered by Config.Toast of the app, or as the
// plain toast when the app sets none.
func TestREQ_REG_11_DatastarToast(t *testing.T) {
	h := gx.Action(func(c *gx.Ctx, in actRoute) error {
		return c.Toast("File uploaded", gx.ToastSuccess, gx.ToastID("upload"))
	})
	rec := serve(t, h, httptest.NewRequest("POST", "/act", nil))
	body := rec.Body.String()
	for _, want := range []string{
		"event: datastar-patch-elements",
		"selector #gx-toaster",
		"mode append",
		`<div id="gx-toast-upload" role="status" data-gx-toast="" data-kind="success" data-duration="4000">`,
		"File uploaded",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("SSE body lacks %q:\n%s", want, body)
		}
	}
	if n := strings.Count(body, "event: datastar-patch-elements"); n != 1 {
		t.Fatalf("toast sends %d element events, want 1:\n%s", n, body)
	}

	app := gx.New(gx.Config{Adapter: datastar.Adapter(), Toast: func(p gx.ToastPatch) gx.Node {
		return gx.El("output", gx.ToastAttrs(p), gx.Text("app: "+p.Text))
	}})
	app.Group("/", gx.Collect(h))
	req := httptest.NewRequest("POST", "/act", nil)
	req.Header.Set("Datastar-Request", "true")
	wired := httptest.NewRecorder()
	app.ServeHTTP(wired, req)
	if got := wired.Body.String(); !strings.Contains(got, `<output id="gx-toast-upload"`) || !strings.Contains(got, "app: File uploaded") {
		t.Fatalf("SSE body lacks the toast of Config.Toast:\n%s", got)
	}
}

// TestREQ_PLG_04_Assets checks the pinned runtime is served and matches its
// recorded hash (SI-10 groundwork).
func TestREQ_PLG_04_Assets(t *testing.T) {
	app := gx.New(gx.Config{Adapter: datastar.Adapter()})
	rec := httptest.NewRecorder()
	app.ServeHTTP(rec, httptest.NewRequest("GET", "/_gx/datastar.js", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("asset status = %d", rec.Code)
	}
	sum := sha256.Sum256(rec.Body.Bytes())
	if got := hex.EncodeToString(sum[:]); got != "727844adfc825ee651fb93c544a2a739986f9a21820a94524b35f0cac470cf91" {
		t.Fatalf("datastar.js hash = %s", got)
	}
	if !strings.Contains(rec.Body.String(), "Datastar v1.0.4") {
		t.Fatalf("asset is not Datastar v1.0.4")
	}
}

// TestREQ_PLG_04_ImportsOnlyPublicAPI checks an adapter uses public gx API
// only (REQ-PLG-04).
func TestREQ_PLG_04_ImportsOnlyPublicAPI(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	allowed := func(path string) bool {
		if path == "github.com/alternayte/gx" {
			return true
		}
		if strings.HasPrefix(path, "github.com/starfederation/datastar-go/") {
			return true
		}
		first := path
		if i := strings.IndexByte(path, '/'); i >= 0 {
			first = path[:i]
		}
		return !strings.Contains(first, ".")
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		src, err := os.ReadFile(e.Name())
		if err != nil {
			t.Fatal(err)
		}
		file, err := parser.ParseFile(token.NewFileSet(), e.Name(), src, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range file.Imports {
			path, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				t.Fatal(err)
			}
			if !allowed(path) {
				t.Errorf("%s imports %q; adapters use public API only", e.Name(), path)
			}
		}
	}
}

// TestREQ_ACT_10_ActionAnswersWithoutEventStreamAccept: a POST with no
// Accept: text/event-stream and no Datastar header still gets the patches.
// The app buffers that response, and the SDK needs a writer that flushes
// (G4-C3).
func TestREQ_ACT_10_ActionAnswersWithoutEventStreamAccept(t *testing.T) {
	h := gx.Action(func(c *gx.Ctx, in actRoute) error {
		return c.Patch(gx.El("span", gx.Attrs{{Key: "id", Value: "count"}}, gx.Text("2")))
	})
	app := gx.New(gx.Config{Adapter: datastar.Adapter()})
	app.Group("/", gx.Collect(h))
	rec := httptest.NewRecorder()
	func() {
		defer func() {
			if r := recover(); r != nil {
				t.Fatalf("the action panicked: %v", r)
			}
		}()
		app.ServeHTTP(rec, httptest.NewRequest("POST", "/act", nil))
	}()
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body %q", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("Content-Type = %q, want text/event-stream", ct)
	}
	if !strings.Contains(rec.Body.String(), `<span id="count">2</span>`) {
		t.Fatalf("the answer lacks the patch:\n%s", rec.Body.String())
	}
}

// TestREQ_ACT_08_DatastarOn checks the attribute of an action invocation for
// each event modifier and each special event.
func TestREQ_ACT_08_DatastarOn(t *testing.T) {
	old := gx.AdapterOf(nil)
	defer gx.SetAdapter(old)
	gx.SetAdapter(datastar.Adapter())
	// A click, a double click and a submit start with the guard of the
	// runtime; each other user event and .concurrent keep the mark and
	// drop the guard, so the newest request wins; a background event has
	// neither (REQ-ACT-08).
	const guard, mark = "__gx.pend(el)&amp;&amp;", "__gx.pend(el,1)&amp;&amp;"
	// A poll skips a tick while the page is hidden or while the request
	// of its last tick is open, and runs on gx-tick when the page shows
	// again; .background keeps each tick (REQ-ACT-11).
	const tick = "__gx.tick(el)&amp;&amp;@post(&#39;/act&#39;, {headers: {&#39;Gx-Action&#39;: &#39;1&#39;}})"
	for _, tc := range []struct{ spec, want string }{
		{"click", `data-on:click="` + guard + `@post(&#39;/act&#39;, {headers: {&#39;Gx-Action&#39;: &#39;1&#39;}})"`},
		{"click.prevent", `data-on:click__prevent="` + guard + `@post(&#39;/act&#39;, {headers: {&#39;Gx-Action&#39;: &#39;1&#39;}})"`},
		{"click.stop.once", `data-on:click__stop__once="` + guard + `@post(&#39;/act&#39;, {headers: {&#39;Gx-Action&#39;: &#39;1&#39;}})"`},
		{"click.outside", `data-on:click__outside="` + guard + `@post(&#39;/act&#39;, {headers: {&#39;Gx-Action&#39;: &#39;1&#39;}})"`},
		{"dblclick", `data-on:dblclick="` + guard + `@post(&#39;/act&#39;, {headers: {&#39;Gx-Action&#39;: &#39;1&#39;}})"`},
		{"submit", `data-on:submit="` + guard + `@post(&#39;/act&#39;, {headers: {&#39;Gx-Action&#39;: &#39;1&#39;}})"`},
		{"keydown.window", `data-on:keydown__window="` + mark + `@post(&#39;/act&#39;, {headers: {&#39;Gx-Action&#39;: &#39;1&#39;}})"`},
		{"input.debounce(300ms)", `data-on:input__debounce.300ms="` + mark + `@post(&#39;/act&#39;, {headers: {&#39;Gx-Action&#39;: &#39;1&#39;}})"`},
		{"scroll.throttle(1s)", `data-on:scroll__throttle.1s="` + mark + `@post(&#39;/act&#39;, {headers: {&#39;Gx-Action&#39;: &#39;1&#39;}})"`},
		{"click.concurrent", `data-on:click="` + mark + `@post(&#39;/act&#39;, {headers: {&#39;Gx-Action&#39;: &#39;1&#39;}})"`},
		{"click.concurrent.prevent", `data-on:click__prevent="` + mark + `@post(&#39;/act&#39;, {headers: {&#39;Gx-Action&#39;: &#39;1&#39;}})"`},
		{"load", `data-init="@post(&#39;/act&#39;, {headers: {&#39;Gx-Action&#39;: &#39;1&#39;}})"`},
		{"visible", `data-on-intersect="@post(&#39;/act&#39;, {headers: {&#39;Gx-Action&#39;: &#39;1&#39;}})"`},
		{"interval(5s)", `data-on-interval__duration.5s="` + tick + `" data-on:gx-tick="` + tick + `" data-gx-tick=""`},
		{"interval(5s).concurrent", `data-on-interval__duration.5s="` + tick + `" data-on:gx-tick="` + tick + `" data-gx-tick=""`},
		{"interval(5s).background", `data-on-interval__duration.5s="@post(&#39;/act&#39;, {headers: {&#39;Gx-Action&#39;: &#39;1&#39;}})"`},
		{"topic", `data-on:gx-topic="@post(&#39;/act&#39;, {headers: {&#39;Gx-Action&#39;: &#39;1&#39;}})"`},
	} {
		got := gx.String(gx.El("i", gx.Attrs{gx.On(tc.spec, "POST", "/act", "")}))
		if want := "<i " + tc.want + "></i>"; got != want {
			t.Errorf("on:%s = %s, want %s", tc.spec, got, want)
		}
	}
}

// TestREQ_ISL_17_DatastarEvent checks the wire of a domain event: one hidden
// element whose load expression dispatches the event on the root element of
// the invoking component. A dollar sign and an at sign of the detail do not
// reach Datastar as characters, so Datastar reads no signal and no action in
// the data.
func TestREQ_ISL_17_DatastarEvent(t *testing.T) {
	type detail struct {
		Count int    `json:"count"`
		Note  string `json:"note"`
	}
	changed := gx.Event[detail]("cart-changed")
	h := gx.Action(func(c *gx.Ctx, in actRoute) error {
		c.Emit(changed(detail{Count: 3, Note: `$qty @post('/x') "q" <b>`}))
		return nil
	})
	req := httptest.NewRequest("POST", "/act", nil)
	req.Header.Set("Gx-Scope", "cart.Cart.42")
	body := serve(t, h, req).Body.String()
	for _, want := range []string{
		"event: datastar-patch-elements",
		"selector body",
		"mode append",
		`<span hidden data-init="(document.querySelector(&#39;[data-gx-instance=&#34;cart.Cart.42&#34;]&#39;)||document).dispatchEvent(new CustomEvent(&#39;cart-changed&#39;,{bubbles:true,detail:{&#34;count&#34;:3,&#34;note&#34;:&#34;\u0024qty \u0040post(&#39;/x&#39;) \&#34;q\&#34; \u003cb\u003e&#34;}}));el.remove()"></span>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the answer has no %s\n%s", want, body)
		}
	}
	if strings.Contains(body, "$") || strings.Contains(body, "@") {
		t.Errorf("the answer holds a dollar sign or an at sign as a character:\n%s", body)
	}

	// With no scope the event goes to the document.
	body = serve(t, h, httptest.NewRequest("POST", "/act", nil)).Body.String()
	if !strings.Contains(body, `data-init="document.dispatchEvent(new CustomEvent(`) {
		t.Errorf("the answer with no scope:\n%s", body)
	}
}

// updatePair is what the compiler writes for two fragments:
//
//	<p #a>{a}</p><p #b>{b}</p>
var updatePair = gx.NewTemplate(
	[]string{"<p", ">", "</p><p", ">", "</p>"},
	[]int{0, 1, 0, 1},
	[]gx.TemplateEl{
		{Slot: 0, Start: 0, EndStatic: 2, End: len("</p>")},
		{Slot: 2, Start: len("</p>"), EndStatic: 4, End: len("</p>")},
	},
	[]gx.TemplateRoot{{El: 0, Slot: -1}, {El: 1, Slot: -1}},
)

func updateNode(a, b string) gx.Node {
	return updatePair.With(
		gx.OpenFragment("p", gx.Attrs{{Key: "id", Value: "pair-a"}}), gx.Text(a),
		gx.OpenFragment("p", gx.Attrs{{Key: "id", Value: "pair-b"}}), gx.Text(b),
	)
}

// TestREQ_ACT_16_UpdateContract checks c.Update on the wire of this adapter:
// the answer holds the fragment whose hash differs from the hash of the
// request, and a request with no hashes gets each fragment (REQ-ACT-16).
func TestREQ_ACT_16_UpdateContract(t *testing.T) {
	page := gx.StringRequest(httptest.NewRequest("GET", "/page", nil), updateNode("one", "two"))
	var have []string
	for _, m := range regexp.MustCompile(`id="([^"]+)" data-gx-h="([0-9a-f]{8})"`).FindAllStringSubmatch(page, -1) {
		have = append(have, m[1]+"="+m[2])
	}
	if len(have) != 2 {
		t.Fatalf("the fixture is wrong: the page has the hashes %v:\n%s", have, page)
	}
	h := gx.Action(func(c *gx.Ctx, in actRoute) error { return c.Update(updateNode("one", "three")) })

	req := httptest.NewRequest("POST", "/act", nil)
	req.Header.Set("Gx-Fragments", strings.Join(have, ","))
	body := serve(t, h, req).Body.String()
	if !strings.Contains(body, `id="pair-b"`) || !strings.Contains(body, "three") {
		t.Errorf("the answer lacks the changed fragment:\n%s", body)
	}
	if strings.Contains(body, `id="pair-a"`) {
		t.Errorf("the answer holds a fragment that did not change:\n%s", body)
	}

	body = serve(t, h, httptest.NewRequest("POST", "/act", nil)).Body.String()
	if !strings.Contains(body, `id="pair-a"`) || !strings.Contains(body, `id="pair-b"`) {
		t.Errorf("a request with no hashes did not get each fragment:\n%s", body)
	}
}

// rulesRoute is an action input whose rules fail for a quantity over 5.
type rulesRoute struct{ Qty int }

func (rulesRoute) Pattern() string { return "POST /rules" }

func (in *rulesRoute) Bind(r *http.Request) error {
	in.Qty = 99
	return nil
}

func (in *rulesRoute) Rules() gx.Rules {
	return gx.Rules{gx.Field(&in.Qty, gx.Max(5))}
}

// TestREQ_ACT_18_RuleFailureAnswersAnErrorToast checks the answer of an on:
// action whose rules fail: status 200, the Gx-Error header and an error
// toast in the event stream, the wire of a handler error. The runtime then
// shows the toast and puts optimistic signals back.
func TestREQ_ACT_18_RuleFailureAnswersAnErrorToast(t *testing.T) {
	h := gx.Action(func(c *gx.Ctx, in rulesRoute) error { return nil })
	rec := serve(t, h, httptest.NewRequest("POST", "/rules", nil))
	body := rec.Body.String()
	if rec.Code != http.StatusOK || rec.Header().Get("Gx-Error") != "1" || !strings.Contains(rec.Header().Get("Content-Type"), "text/event-stream") {
		t.Fatalf("rule failure = %d, Gx-Error %q, Content-Type %q, want 200 with Gx-Error and an event stream", rec.Code, rec.Header().Get("Gx-Error"), rec.Header().Get("Content-Type"))
	}
	for _, want := range []string{"selector #gx-toaster", `data-kind="error"`, "at most 5"} {
		if !strings.Contains(body, want) {
			t.Fatalf("SSE body lacks %q:\n%s", want, body)
		}
	}
}
