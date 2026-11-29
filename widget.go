package gx

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/alternayte/gx/internal/elementname"
)

// widget is the typed widget handler built by Widget (REQ-ISL-10).
type widget[In any, P any] struct {
	pattern string
	tag     string
	attrs   []string
	bind    func(*http.Request) (In, error)
	load    func(*Ctx, In) (P, error)
	view    func(P) Node
	// app is the app that mounts the widget: it names the island loader
	// below the hash of its runtime set (REQ-RTE-21).
	app *App
}

// setApp records the app that mounts the widget.
func (wd *widget[In, P]) setApp(a *App) { wd.app = a }

// Widget builds a widget from a loader and a view (REQ-ISL-10, DR-09). A
// widget is a component that a page of a different site uses as a custom
// element. This server renders it.
//
// The element sends its attributes as the query of the GET route of In, and
// puts the HTML of the answer into its shadow root. The fields of In are the
// attributes of the element (REQ-ISL-15). The loader makes the props; the
// host never sends props.
//
// Tag gives the widget its element name. Mount the widget in a Group with
// gx.AllowOrigins, or no page of a different origin can load it.
func Widget[In any, P any](load func(*Ctx, In) (P, error), view func(P) Node) *widget[In, P] {
	var zero In
	b, ok := any(&zero).(Binder)
	if !ok {
		panic("gx: Widget input type needs generated Pattern and Bind methods")
	}
	a, ok := any(zero).(interface{ GxWidgetAttrs() []string })
	if !ok {
		panic("gx: Widget input type needs a generated GxWidgetAttrs method; run gx generate")
	}
	pattern := b.Pattern()
	if method, _, _ := strings.Cut(pattern, " "); method != http.MethodGet {
		panic("gx: Widget input type needs a GET route; " + pattern + " is not one")
	}
	bind := func(r *http.Request) (In, error) {
		var in In
		err := any(&in).(Binder).Bind(r)
		return in, err
	}
	return &widget[In, P]{pattern: pattern, attrs: a.GxWidgetAttrs(), bind: bind, load: load, view: view}
}

// Tag sets the name of the custom element, for example "acme-cart". It
// panics for a name that the browser does not accept for a custom element.
func (wd *widget[In, P]) Tag(name string) *widget[In, P] {
	if problem := elementname.Problem(name); problem != "" {
		panic("gx: Widget tag " + quoteTag(name) + ": " + problem + ". Use a name such as acme-cart.")
	}
	wd.tag = name
	return wd
}

// Pattern implements Handler.
func (wd *widget[In, P]) Pattern() string { return wd.pattern }

// widgetTag returns the element name of the widget, for the mount check.
func (wd *widget[In, P]) widgetTag() string { return wd.tag }

// widgetAttrs returns the attributes of the element, for its element file.
func (wd *widget[In, P]) widgetAttrs() []string { return wd.attrs }

// ServeHTTP binds the attributes, checks the rules, runs the loader and
// answers with the HTML of the view as JSON.
func (wd *widget[In, P]) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	setWidgetBuild(w)
	in, err := wd.bind(r)
	if err != nil {
		writeWidgetError(w, http.StatusBadRequest, "gx.bad_attribute", "")
		return
	}
	// The host is not trusted: its attributes pass the rules of the
	// input before the loader reads them (DR-07).
	if fv := RunRulesContext(r.Context(), &in); fv != nil {
		writeWidgetError(w, http.StatusBadRequest, fv.Key, fv.Field)
		return
	}
	props, err := wd.load(&Ctx{W: w, R: r}, in)
	if err != nil {
		status := statusFor(err)
		writeWidgetError(w, status, widgetErrorKey(status), "")
		return
	}
	name, _ := widgetScript()
	if !isWidgetRequest(r) {
		// The render of a widget route is the render for a widget, also
		// when the request does not say so.
		r = r.Clone(r.Context())
		r.Header.Set(widgetHeader, wd.tag)
	}
	writeWidgetJSON(w, http.StatusOK, widgetAnswer{
		Tag:    wd.tag,
		HTML:   StringRequest(r, wd.view(props)),
		Script: BasePath() + "/_gx/" + name,
		// The widget script loads the bundle when the HTML has a marker
		// of a behaviour module, or when a toast comes.
		Behaviors: BasePath() + "/_gx/" + widgetBehaviors(),
		Islands:   wd.islandsURL(),
		Style:     widgetStylePath(wd.tag),
		Build:     buildID(),
	})
}

// islandsURL returns the URL of the island loader: below the hash of the
// runtime set of the app, or the old URL for a widget that no app mounts.
func (wd *widget[In, P]) islandsURL() string {
	if wd.app != nil {
		return wd.app.runtimeURL("island.js")
	}
	return BasePath() + "/_gx/island.js"
}

// widgetAnswer is the first answer of a widget route.
type widgetAnswer struct {
	Tag  string `json:"tag,omitempty"`
	HTML string `json:"html,omitempty"`
	// Script is the path of the widget script of this build.
	Script string `json:"script,omitempty"`
	// Behaviors is the path of the bundle of the behaviour modules.
	Behaviors string `json:"behaviors,omitempty"`
	// Islands is the path of the island loader. The widget script loads it
	// when the HTML has an island.
	Islands string `json:"islands,omitempty"`
	// Style is the path of the stylesheet of the widget, when the app
	// installed one.
	Style string `json:"style,omitempty"`
	// Build names the build of the server.
	Build string       `json:"build,omitempty"`
	Error *widgetError `json:"error,omitempty"`
}

// widgetError is the error of a widget answer. It holds a status and a
// message key, and no text of the server: the host is a different origin
// (REQ-ISL-16).
type widgetError struct {
	Status int    `json:"status"`
	Key    string `json:"key"`
	Field  string `json:"field,omitempty"`
}

func widgetErrorKey(status int) string {
	switch status {
	case http.StatusNotFound:
		return "gx.not_found"
	case http.StatusForbidden:
		return "gx.forbidden"
	case http.StatusUnauthorized:
		return "gx.unauthorized"
	}
	return "gx.error"
}

func writeWidgetError(w http.ResponseWriter, status int, key, field string) {
	writeWidgetJSON(w, status, widgetAnswer{Build: buildID(), Error: &widgetError{Status: status, Key: key, Field: field}})
}

// widgetBuildHeader names the build of the server on an answer to a widget.
const widgetBuildHeader = "Gx-Build"

// setWidgetBuild puts the build of the server on an answer to a widget
// (REQ-ISL-19: each answer carries the hash of the build). An answer with no
// body, as the 204 of an action with no patch, has it too, so an open widget
// sees a new build at its next action. The header is exposed: the widget
// script of a host page of a different origin reads it.
func setWidgetBuild(w http.ResponseWriter) {
	h := w.Header()
	h.Set(widgetBuildHeader, buildID())
	h.Add("Access-Control-Expose-Headers", widgetBuildHeader)
}

func writeWidgetJSON(w http.ResponseWriter, status int, a widgetAnswer) {
	body, err := json.Marshal(a)
	if err != nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "application/json; charset=utf-8")
	// The answer is for one user and one build.
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

func quoteTag(name string) string {
	b, _ := json.Marshal(name)
	return string(b)
}
