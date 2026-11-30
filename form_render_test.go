package gx_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/alternayte/gx"
)

// signupFormStub is a hand-written stand-in for the generated form type.
type signupFormStub struct {
	gx.FormMeta
	Email gx.FormField[string]
	Age   gx.FormField[int]
}

type signupPropsStub struct{ F signupFormStub }

func (p *signupPropsStub) GxSetForm(v gx.FormValue) { p.F = v.(signupFormStub) }

type signupInStub struct {
	Email string
	Age   int
}

func (in *signupInStub) Pattern() string { return "POST /signup" }

func (in *signupInStub) GxBindForm(r *http.Request) (map[string]string, error) {
	errs := map[string]string{}
	if v := r.FormValue("email"); v != "" {
		in.Email = v
	}
	if v := r.FormValue("age"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			errs["age"] = "invalid"
		} else {
			in.Age = n
		}
	}
	return errs, nil
}

func (in *signupInStub) Rules() gx.Rules {
	return gx.Rules{
		gx.Field(&in.Email, gx.Required, gx.Email),
		gx.Field(&in.Age, gx.Min(18)),
	}
}

func (in *signupInStub) GxNewForm() gx.FormInput { return &signupInStub{} }

func (in *signupInStub) GxRunForm(ctx *gx.Ctx, fn any) error {
	return fn.(func(*gx.Ctx, *signupInStub) error)(ctx, in)
}

func (in *signupInStub) GxFieldName(ptr any) string {
	switch ptr {
	case any(&in.Email):
		return "email"
	case any(&in.Age):
		return "age"
	}
	return ""
}

func (in *signupInStub) GxFormValue(errs map[string]string) gx.FormValue {
	f := signupFormStub{FormMeta: gx.FormMeta{Name: "signup", ID: "signup-form", Action: "/signup", Method: "POST"}}
	emailKey := errs["email"]
	f.Email = gx.FormField[string]{
		Name: "email", ID: "signup-email", Value: in.Email,
		ErrorKey: emailKey, Error: gx.Translate(emailKey, gx.DefaultMessage(emailKey)),
		Constraints: gx.Attrs{gx.Bool("required", true)},
		ValidateURL: "/signup?gx-validate=email",
	}
	ageKey := errs["age"]
	f.Age = gx.FormField[int]{
		Name: "age", ID: "signup-age", Value: in.Age,
		ErrorKey: ageKey, Error: gx.Translate(ageKey, gx.DefaultMessage(ageKey)),
	}
	return f
}

// signupViewStub renders the page that holds the form (REQ-FRM-02).
func signupViewStub(p signupPropsStub) gx.Node {
	return gx.El("main", nil,
		gx.El("form", p.F.Attrs(),
			gx.El("input", p.F.Email.Attrs()),
			gx.El("p", gx.Attrs{{Key: "id", Value: "signup-email-error"}, {Key: "role", Value: "alert"}}, gx.Text(p.F.Email.Error)),
			gx.El("p", gx.Attrs{{Key: "id", Value: "signup-age-error"}, {Key: "role", Value: "alert"}}, gx.Text(p.F.Age.Error)),
		),
	)
}

// TestREQ_FRM_02_FormHandler covers the form action: rules gate the handler,
// a rule failure and a FieldError re-render with the error, and the success
// path redirects.
func TestREQ_FRM_02_FormHandler(t *testing.T) {
	ran := 0
	form := gx.Form(func(c *gx.Ctx, in *signupInStub) error {
		ran++
		if in.Email == "taken@example.com" {
			return gx.FieldError(&in.Email, "email.taken")
		}
		return c.Redirect(gx.URL("/done"))
	}, signupViewStub)

	post := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/signup", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		form.ServeHTTP(rec, req)
		return rec
	}

	// An empty email fails the rule; the handler must not run.
	rec := post("email=&age=20")
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid submit status = %d, want 422", rec.Code)
	}
	if ran != 0 {
		t.Fatalf("handler ran %d times before the rules passed", ran)
	}
	if !strings.Contains(rec.Body.String(), "This field is required.") {
		t.Fatalf("422 body lacks the rule error:\n%s", rec.Body.String())
	}

	// A value that fails a conversion is a field error, not a 400
	// (REQ-FRM-07).
	rec = post("email=a@b.co&age=abc")
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "Enter a valid value.") {
		t.Fatalf("conversion error: status %d body %q", rec.Code, rec.Body.String())
	}
	if ran != 0 {
		t.Fatalf("handler ran on a conversion error")
	}

	// The handler's field error re-renders the form.
	rec = post("email=taken@example.com&age=20")
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("FieldError status = %d, want 422", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "email.taken") {
		t.Fatalf("FieldError body lacks the key:\n%s", rec.Body.String())
	}
	if ran != 1 {
		t.Fatalf("handler ran %d times, want 1", ran)
	}

	// A valid submit redirects with 303.
	rec = post("email=a@b.co&age=20")
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/done" {
		t.Fatalf("valid submit = %d %q, want 303 /done", rec.Code, rec.Header().Get("Location"))
	}
	if ran != 2 {
		t.Fatalf("handler ran %d times, want 2", ran)
	}
}

// TestREQ_FRM_03_FieldAttrs covers the generated field attributes: name, id,
// value, constraints and the aria state (REQ-FRM-03, REQ-FRM-11).
func TestREQ_FRM_03_FieldAttrs(t *testing.T) {
	f := gx.FormField[string]{
		Name:        "email",
		ID:          "signup-email",
		Value:       "a@b.co",
		Error:       "This field is required.",
		ErrorKey:    "required",
		Constraints: gx.Attrs{gx.Bool("required", true), {Key: "type", Value: "email"}},
	}
	got := map[string]string{}
	for _, a := range f.Attrs() {
		if a.Kind == gx.AttrBool {
			got[a.Key] = "true"
			continue
		}
		got[a.Key] = a.Value
	}
	for key, want := range map[string]string{
		"name":             "email",
		"id":               "signup-email",
		"value":            "a@b.co",
		"required":         "true",
		"aria-invalid":     "true",
		"aria-describedby": "signup-email-error",
	} {
		if got[key] != want {
			t.Fatalf("attribute %s = %q, want %q", key, got[key], want)
		}
	}
	if inputType := f.FieldInputType("text"); inputType != "email" {
		t.Fatalf("FieldInputType = %q, want email", inputType)
	}
	if _, ok := got["type"]; ok {
		t.Fatalf("Attrs carries the rule type; the component sets it: %+v", got)
	}

	boolField := gx.FormField[bool]{Name: "terms", ID: "signup-terms", Value: true}
	attrs := boolField.Attrs()
	if attrValueOf(attrs, "checked") != "true" {
		t.Fatalf("bool field lacks checked: %+v", attrs)
	}
	if attrValueOf(attrs, "value") != "" {
		t.Fatalf("bool field has a value attribute: %+v", attrs)
	}
}

func attrValueOf(attrs gx.Attrs, key string) string {
	for _, a := range attrs {
		if a.Key == key {
			return a.Value
		}
	}
	return ""
}

// captureAdapter records the patches of a form or action answer.
type captureAdapter struct{ patches []gx.Patch }

func (a *captureAdapter) Name() string                          { return "capture" }
func (a *captureAdapter) Signals() bool                         { return true }
func (a *captureAdapter) Runtime() gx.Node                      { return nil }
func (a *captureAdapter) Assets() map[string][]byte             { return nil }
func (a *captureAdapter) ReadSignals(*http.Request, any) error  { return nil }
func (a *captureAdapter) Invoke(string, string, string) gx.Attr { return gx.Attr{} }
func (a *captureAdapter) On(gx.Invocation) []gx.Attr            { return nil }
func (a *captureAdapter) Respond(_ http.ResponseWriter, _ *http.Request, res *gx.Response) error {
	a.patches = append(a.patches, res.Patches...)
	return nil
}

// TestREQ_FRM_06_ValidateAction pins the live validation patch: the target
// is the field error element and a fix morphs it empty (REQ-FRM-06).
func TestREQ_FRM_06_ValidateAction(t *testing.T) {
	old := gx.AdapterOf(nil)
	adapter := &captureAdapter{}
	gx.SetAdapter(adapter)
	defer gx.SetAdapter(old)

	form := gx.Form(func(c *gx.Ctx, in *signupInStub) error { return nil }, signupViewStub)
	validate := func(value string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/signup?gx-validate=email", strings.NewReader("email="+value))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Datastar-Request", "true")
		rec := httptest.NewRecorder()
		form.ServeHTTP(rec, req)
		return rec
	}

	validate("nope")
	if len(adapter.patches) != 1 {
		t.Fatalf("patches = %d, want 1", len(adapter.patches))
	}
	patch, ok := adapter.patches[0].(gx.ElementPatch)
	if !ok {
		t.Fatalf("patch = %T, want gx.ElementPatch", adapter.patches[0])
	}
	if patch.Target != "#signup-email-error" {
		t.Fatalf("target = %q, want #signup-email-error", patch.Target)
	}
	if body := gx.String(patch.Node); !strings.Contains(body, "must be a valid email address") {
		t.Fatalf("patch body = %q", body)
	}

	adapter.patches = nil
	validate("a@b.co")
	patch, ok = adapter.patches[0].(gx.ElementPatch)
	if !ok || patch.Target != "#signup-email-error" {
		t.Fatalf("fix patch = %#v", adapter.patches)
	}
	if body := gx.String(patch.Node); strings.Contains(body, "must be") {
		t.Fatalf("fix patch still holds an error: %q", body)
	}
}

// TestREQ_FRM_05_SubmitPaths covers the two submit transports: without an
// adapter the invalid submit answers 422 with the full page and the valid
// submit answers 303; with an adapter only the form element is patched.
func TestREQ_FRM_05_SubmitPaths(t *testing.T) {
	old := gx.AdapterOf(nil)
	adapter := &captureAdapter{}
	gx.SetAdapter(adapter)
	defer gx.SetAdapter(old)

	form := gx.Form(func(c *gx.Ctx, in *signupInStub) error {
		return c.Redirect(gx.URL("/done"))
	}, signupViewStub)

	post := func(headers map[string]string, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/signup", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		form.ServeHTTP(rec, req)
		return rec
	}

	// JS off: an invalid submit answers 422 with the full page, the bound
	// values and the errors.
	rec := post(nil, "email=a@b.co&age=3")
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid submit status = %d, want 422", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "<main") || !strings.Contains(body, `value="a@b.co"`) {
		t.Fatalf("422 body is not the full page with values:\n%s", body)
	}
	if !strings.Contains(body, "This value is too small.") {
		t.Fatalf("422 body lacks the error:\n%s", body)
	}

	// JS off: a valid submit answers 303.
	rec = post(nil, "email=a@b.co&age=20")
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/done" {
		t.Fatalf("valid submit = %d %q, want 303 /done", rec.Code, rec.Header().Get("Location"))
	}

	// With an adapter and an event-stream request only the form element is
	// patched.
	adapter.patches = nil
	rec = post(map[string]string{"Datastar-Request": "true"}, "email=a@b.co&age=3")
	if rec.Code != http.StatusOK {
		t.Fatalf("adapter invalid submit status = %d, want 200", rec.Code)
	}
	if len(adapter.patches) != 1 {
		t.Fatalf("patches = %d, want 1", len(adapter.patches))
	}
	patch, ok := adapter.patches[0].(gx.ElementPatch)
	if !ok {
		t.Fatalf("patch = %T, want gx.ElementPatch", adapter.patches[0])
	}
	if patch.Target != "#signup-form" || patch.Mode != gx.ModeMorph {
		t.Fatalf("patch target/mode = %q/%v, want #signup-form/morph", patch.Target, patch.Mode)
	}
	patched := gx.String(patch.Node)
	if !strings.Contains(patched, "<form") || strings.Contains(patched, "<main") {
		t.Fatalf("patch is not the form element alone: %q", patched)
	}
}

// TestREQ_FRM_11_FieldAccessibility covers the server-rendered aria state:
// aria-invalid and aria-describedby for the hint and the error, the extra
// described-by ids a field component adds, and the error element.
func TestREQ_FRM_11_FieldAccessibility(t *testing.T) {
	f := gx.FormField[string]{
		Name: "email", ID: "signup-email", Value: "a@b.co",
		Hint: "We never share it.", Error: "This field is required.", ErrorKey: "required",
	}
	attrs := f.Attrs()
	if attrValueOf(attrs, "aria-invalid") != "true" {
		t.Fatalf("invalid field lacks aria-invalid: %+v", attrs)
	}
	if got := attrValueOf(attrs, "aria-describedby"); got != "signup-email-hint signup-email-error" {
		t.Fatalf("aria-describedby = %q, want the hint then the error", got)
	}

	ctrl := gx.FieldControlAttrs(f)
	if got := attrValueOf(ctrl, "aria-describedby"); got != "signup-email-hint signup-email-error" {
		t.Fatalf("control aria-describedby = %q", got)
	}
	ctrl = gx.FieldControlAttrs(f, "email-note")
	if got := attrValueOf(ctrl, "aria-describedby"); got != "signup-email-hint signup-email-error email-note" {
		t.Fatalf("merged aria-describedby = %q", got)
	}
	ctrl = gx.FieldControlAttrs(f, "signup-email-hint")
	if got := attrValueOf(ctrl, "aria-describedby"); got != "signup-email-hint signup-email-error" {
		t.Fatalf("duplicate described-by = %q", got)
	}

	node := gx.FieldErrorNode("signup-email", "This field is required.")
	body := gx.String(node)
	for _, want := range []string{`id="signup-email-error"`, `role="alert"`, "This field is required."} {
		if !strings.Contains(body, want) {
			t.Fatalf("error node %q lacks %q", body, want)
		}
	}
}

// TestREQ_FRM_10_Translator covers the message keys, the English defaults
// and a custom translator (REQ-FRM-10).
func TestREQ_FRM_10_Translator(t *testing.T) {
	if got := gx.Translate("required", gx.DefaultMessage("required")); got != "This field is required." {
		t.Fatalf("default message = %q", got)
	}
	if got := gx.DefaultMessage("email.taken"); got != "email.taken" {
		t.Fatalf("a key without a default = %q, want the key", got)
	}
	gx.SetTranslator(func(key, fallback string) string {
		if key == "email.taken" {
			return "That address is not free."
		}
		return fallback
	})
	defer gx.SetTranslator(nil)
	if got := gx.Translate("email.taken", gx.DefaultMessage("email.taken")); got != "That address is not free." {
		t.Fatalf("translated message = %q", got)
	}
	if got := gx.Translate("required", gx.DefaultMessage("required")); got != "This field is required." {
		t.Fatalf("fallback message = %q", got)
	}

	// The form value uses the translator for a rule key (REQ-FRM-10).
	in := &signupInStub{Email: "taken@example.com"}
	f := in.GxFormValue(map[string]string{"email": "email.taken"}).(signupFormStub)
	if f.Email.Error != "That address is not free." || f.Email.ErrorKey != "email.taken" {
		t.Fatalf("field error = %q key %q", f.Email.Error, f.Email.ErrorKey)
	}
}

// TestREQ_ISL_20_FormInWidget covers a form inside a widget: the answers of
// an invalid submit, a valid submit and a live validation are steps for the
// widget, with no adapter of the app (REQ-ISL-20).
func TestREQ_ISL_20_FormInWidget(t *testing.T) {
	old := gx.AdapterOf(nil)
	adapter := &captureAdapter{}
	gx.SetAdapter(adapter)
	defer gx.SetAdapter(old)

	form := gx.Form(func(c *gx.Ctx, in *signupInStub) error {
		return c.Redirect(gx.URL("/done"))
	}, signupViewStub)
	type step struct{ Op, Mode, Target, HTML, URL string }
	post := func(target, body string) (int, []step, string) {
		req := httptest.NewRequest("POST", target, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Gx-Widget", "acme-signup")
		rec := httptest.NewRecorder()
		form.ServeHTTP(rec, req)
		var answer struct {
			Ops []step `json:"ops"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil {
			t.Fatalf("the answer is not JSON: %v\n%s", err, rec.Body.String())
		}
		return rec.Code, answer.Ops, rec.Body.String()
	}

	// An invalid submit morphs the form element, with the values and the
	// error.
	code, ops, body := post("/signup", "email=a@b.co&age=3")
	if code != http.StatusOK || len(ops) != 1 || ops[0].Op != "patch" || ops[0].Mode != "morph" || ops[0].Target != "#signup-form" {
		t.Fatalf("invalid submit: status %d, answer %s", code, body)
	}
	if !strings.HasPrefix(ops[0].HTML, "<form") || !strings.Contains(ops[0].HTML, `value="a@b.co"`) || !strings.Contains(ops[0].HTML, "This value is too small.") {
		t.Fatalf("the patch is not the form with its values and its error: %s", ops[0].HTML)
	}

	// A valid submit gives the redirect as a step: the host decides.
	code, ops, body = post("/signup", "email=a@b.co&age=20")
	if code != http.StatusOK || len(ops) != 1 || ops[0].Op != "redirect" || ops[0].URL != "/done" {
		t.Fatalf("valid submit: status %d, answer %s", code, body)
	}

	// Live validation patches the error element of one field.
	code, ops, body = post("/signup?gx-validate=email", "email=nope")
	if code != http.StatusOK || len(ops) != 1 || ops[0].Target != "#signup-email-error" || !strings.Contains(ops[0].HTML, "must be a valid email address") {
		t.Fatalf("live validation: status %d, answer %s", code, body)
	}

	if len(adapter.patches) != 0 {
		t.Errorf("the adapter of the app wrote %d patches of a widget", len(adapter.patches))
	}
}

// TestREQ_FRM_03_KeyEncoding checks that the key of a form goes into its
// ids in an injective encoding: letters and digits stay, and each other
// byte is _ and two lower-case hex digits. So two keys never give one id,
// and a key never holds the separator of a path (REQ-FRM-03).
func TestREQ_FRM_03_KeyEncoding(t *testing.T) {
	t.Parallel()
	seen := map[string]string{}
	for _, key := range []string{"a.b", "a-b", "a_b", "a_2eb", "a[b]", "a b", "é", "a"} {
		got := gx.FormMeta{Name: "revoke", Key: key}.GxFieldPrefix()
		if other, ok := seen[got]; ok {
			t.Errorf("keys %q and %q give one prefix %q", other, key, got)
		}
		seen[got] = key
	}
	for key, want := range map[string]string{"a.b": "revoke-a_2eb", "A9": "revoke-A9", "a_b": "revoke-a_5fb", "é": "revoke-_c3_a9", "": "revoke"} {
		if got := (gx.FormMeta{Name: "revoke", Key: key}).GxFieldPrefix(); got != want {
			t.Errorf("prefix of key %q = %q, want %q", key, got, want)
		}
	}
	// Key "a" with path "b.c" and key "a-b" with path "c".
	one := gx.FieldID(gx.FormMeta{Name: "f", Key: "a"}.GxFieldPrefix(), "b.c")
	two := gx.FieldID(gx.FormMeta{Name: "f", Key: "a-b"}.GxFieldPrefix(), "c")
	if one == two {
		t.Errorf("two keys give the field id %q", one)
	}
}
