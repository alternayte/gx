package gx_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/alternayte/gx"
)

// TestREQ_FRM_03_PasswordHasNoValue checks that the render writes no value
// attribute on an input of type password: from the attributes of a form
// field after a failed submit, from a static value, with the type in any
// letter case and with the type from a spread. An input of each other type
// keeps its value (REQ-FRM-03).
func TestREQ_FRM_03_PasswordHasNoValue(t *testing.T) {
	field := gx.FormField[string]{Name: "password", ID: "signIn-password", Value: "hunter2", Error: "Wrong code."}
	for name, n := range map[string]gx.Node{
		"field spread":      gx.El("input", gx.JoinAttrs(field.Attrs(), gx.Attrs{{Key: "type", Value: "password"}})),
		"type first":        gx.El("input", gx.JoinAttrs(gx.Attrs{{Key: "type", Value: "password"}}, field.Attrs())),
		"static value":      gx.El("input", gx.Attrs{{Key: "type", Value: "PassWord"}, {Key: "value", Value: "hunter2"}}),
		"type from spread":  gx.El("input", gx.JoinAttrs(gx.Attrs{{Key: "type", Value: "text"}, {Key: "value", Value: "hunter2"}}, gx.Attrs{{Key: "type", Value: "password"}})),
		"upper-case names":  gx.El("input", gx.Attrs{{Key: "TYPE", Value: "password"}, {Key: "Value", Value: "hunter2"}}),
		"upper-case text":   gx.El("input", gx.Attrs{{Key: "type", Value: "password"}, {Key: "type", Value: "text"}, {Key: "TYPE", Value: "password"}, {Key: "VALUE", Value: "hunter2"}}),
		"open tag of value": gx.Open("input", gx.JoinAttrs(field.Attrs(), gx.Attrs{{Key: "type", Value: "password"}})),
	} {
		if got := gx.String(n); strings.Contains(got, "hunter2") || strings.Contains(got, "value=") {
			t.Errorf("%s: %s, want no value", name, got)
		}
	}
	if got := gx.String(gx.El("input", gx.JoinAttrs(field.Attrs(), gx.Attrs{{Key: "type", Value: "text"}}))); !strings.Contains(got, `value="hunter2"`) {
		t.Errorf("text input = %s, want its value", got)
	}
}

// TestREQ_FRM_05_FailedSubmitToast checks the template of the error toast of
// a form submit with no answer that the runtime can apply: a page with a
// toaster and the adapter, or with a Gx form, holds it in its head, rendered
// by the toast renderer of the app; a page with no adapter has none
// (REQ-FRM-05).
func TestREQ_FRM_05_FailedSubmitToast(t *testing.T) {
	form := gx.El("form", gx.Attrs{{Key: "data-gx-form", Value: "signIn"}})
	body := nfr04Serve(t, func() gx.Node { return gx.Frag(form, gx.Toaster()) })
	head, _, _ := strings.Cut(body, "</head>")
	want := `<template data-gx-toast-failed><div id="gx-toast-form-failed" role="alert" data-gx-toast="" data-kind="error"`
	if !strings.Contains(head, want) || !strings.Contains(head, "The form was not sent. Try again.") {
		t.Fatalf("head lacks the failed toast template:\n%s", body)
	}
	if got := nfr04Serve(t, func() gx.Node { return gx.Toaster() }); strings.Contains(got, "data-gx-toast-failed") {
		t.Fatalf("a page with a toaster and no adapter has the template:\n%s", got)
	}
	// A page with a Gx form and no toaster holds the template too: the
	// form module makes a toaster region for it (D-370).
	got := nfr04Serve(t, func() gx.Node { return form })
	if head, _, _ := strings.Cut(got, "</head>"); !strings.Contains(head, want) {
		t.Fatalf("a page with a form and no toaster lacks the template:\n%s", got)
	}
}

// TestNFR_04_FormModuleOnlyWithForm checks that a page loads forms.js only
// when it has a Gx form or a field with live validation (NFR-04,
// REQ-FRM-05).
func TestNFR_04_FormModuleOnlyWithForm(t *testing.T) {
	for name, c := range map[string]struct {
		view gx.Node
		want bool
	}{
		"form":       {gx.El("form", gx.Attrs{{Key: "data-gx-form", Value: "signIn"}}), true},
		"validation": {gx.El("input", gx.Attrs{{Key: "data-gx-validate-url", Value: "/x?gx-validate=a"}}), true},
		"signals":    {gx.El("div", gx.Attrs{{Key: "data-signals", Value: "{}"}}), false},
	} {
		body := nfr04Serve(t, func() gx.Node { return c.view })
		if got := hasRuntime(body, "forms.js"); got != c.want {
			t.Errorf("%s: forms.js = %v, want %v:\n%s", name, got, c.want, body)
		}
	}
}

// TestREQ_FRM_05_PanicAnswers500 checks that a panic of a form handler in a
// request of the runtime answers a plain 500: with no answer the browser can
// send the request again, and the handler runs a second time (REQ-FRM-05).
func TestREQ_FRM_05_PanicAnswers500(t *testing.T) {
	action := gx.Action(func(*gx.Ctx, panicRoute) error { panic("boom") })
	app := gx.New(gx.Config{Adapter: &nfr04Adapter{}})
	app.Group("/", gx.Collect(action))
	req := httptest.NewRequest("POST", "/panic", nil)
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("Datastar-Request", "true")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	rec := httptest.NewRecorder()
	app.ServeHTTP(rec, req)
	if rec.Code != http.StatusInternalServerError || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/plain") {
		t.Fatalf("panic = %d %q %q", rec.Code, rec.Header().Get("Content-Type"), rec.Body.String())
	}
}

type panicRoute struct{}

func (panicRoute) Pattern() string          { return "POST /panic" }
func (panicRoute) Bind(*http.Request) error { return nil }
