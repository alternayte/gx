package gx

import (
	"context"
	_ "embed"
	"net/http"
	"slices"
	"strings"
)

// coreRuntimeJS is the built Gx browser runtime. `just runtime` rebuilds it
// from runtime/js/gx.ts; `checks/runtime.sh` fails when it is stale.
//
//go:embed runtime/js/gx.js
var coreRuntimeJS []byte

// behaviorRuntimeJS is the built component behaviour runtime (REQ-REG-07).
//
//go:embed runtime/js/behavior.js
var behaviorRuntimeJS []byte

// tabsRuntimeJS, toastRuntimeJS and overlayRuntimeJS are the other built
// behaviour modules (REQ-REG-07). A page loads each one by its own marker.
//
//go:embed runtime/js/tabs.js
var tabsRuntimeJS []byte

//go:embed runtime/js/toast.js
var toastRuntimeJS []byte

//go:embed runtime/js/overlay.js
var overlayRuntimeJS []byte

// themeRuntimeJS is the built theme script. It is a classic script: it runs
// before the first paint and sets the stored theme class on the html
// element.
//
//go:embed runtime/js/theme.js
var themeRuntimeJS []byte

// islandRuntimeJS is the built island loader (REQ-ISL-04). A page loads it
// only when it holds an island.
//
//go:embed runtime/js/island.js
var islandRuntimeJS []byte

// toolRuntimeJS is the built tool module (REQ-AI-06). A page loads it only
// when it has an element that invokes a tool.
//
//go:embed runtime/js/tool.js
var toolRuntimeJS []byte

// navRuntimeJS is the built morph navigation module (REQ-RTE-12). A page
// loads it only when it has a layout slot.
//
//go:embed runtime/js/nav.js
var navRuntimeJS []byte

// topicRuntimeJS is the built topic module (REQ-ACT-22). A page loads it
// only when an element listens to a server topic.
//
//go:embed runtime/js/topic.js
var topicRuntimeJS []byte

// formsRuntimeJS is the built form module (REQ-FRM-05). A page loads it
// only when it has a Gx form or a field with live validation.
//
//go:embed runtime/js/forms.js
var formsRuntimeJS []byte

// themeRuntime returns the script tag of the theme script. Each script of
// the runtime names its file below the hash of the runtime set
// (REQ-RTE-21). It has no defer
// and no module type, so the parser runs it before it paints.
func (a *App) themeRuntime() Node {
	return El("script", Attrs{
		{Key: "src", Value: a.runtimeURL("theme.js"), Kind: AttrURL},
	})
}

// coreRuntime returns the script tag of the Gx browser runtime.
func (a *App) coreRuntime() Node {
	return El("script", Attrs{
		{Key: "type", Value: "module"},
		{Key: "src", Value: a.runtimeURL("gx.js"), Kind: AttrURL},
	})
}

// behaviorRuntime returns the script tag of one module of the runtime:
// behavior, tabs, toast or overlay (REQ-REG-07), island, tool, nav, topic
// or forms.
func (a *App) behaviorRuntime(module string) Node {
	return El("script", Attrs{
		{Key: "type", Value: "module"},
		{Key: "src", Value: a.runtimeURL(module + ".js"), Kind: AttrURL},
	})
}

// runtimeNeeds records which optional scripts one page uses (NFR-04). The
// app scans the rendered node tree and injects only what the page needs.
type runtimeNeeds struct {
	// adapter is true when the page uses signals, actions or client
	// expressions.
	adapter bool
	// signals is true when a component of the page declares signals.
	signals bool
	// core is true when the page uses a form, layout-aware navigation or
	// a page-shell behaviour.
	core bool
	// behavior is true when the page uses roving tabindex, a focus trap,
	// dismiss, or open and close (REQ-REG-07).
	behavior bool
	// tabs is true when the page has a tab set.
	tabs bool
	// toast is true when the page has the toaster region. A toast arrives
	// by a later patch, so the region decides.
	toast bool
	// overlay is true when the page has placed content or a sub-menu.
	overlay bool
	// island is true when the page holds a TypeScript island.
	island bool
	// tool is true when an element of the page invokes a tool (REQ-AI-06).
	tool bool
	// nav is true when the page has a layout slot: it loads the morph
	// navigation module (REQ-RTE-12).
	nav bool
	// topic is true when an element of the page listens to a server
	// topic: it loads the topic module (REQ-ACT-22).
	topic bool
	// form is true when the page has a Gx form or a field with live
	// validation: it loads the form module (REQ-FRM-05).
	form bool
	// failed is the template of the error toast of a failed form submit,
	// for a page with the adapter and a toaster, a Gx form or a layout
	// slot (REQ-FRM-05),
	// and of a failed morph navigation for a page with a toaster and a
	// layout slot (REQ-RTE-12).
	failed string
	// noStore is true for a page with a layout slot whose answer is
	// Cache-Control: no-store: the navigation module keeps no copy of it
	// (REQ-RTE-12).
	noStore bool
	// theme is true when the page has a theme control; the stored theme
	// then applies before the first paint.
	theme bool
	// ownDocument is true when the page writes its own html element.
	ownDocument bool
	// nonce is the CSP nonce of the response, or "" (SI-11).
	nonce string
	// shell holds the head of a fragment page for the document shell.
	shell *shellParts
	// pattern is the pattern of the route of the page, for the
	// stylesheet of the route (REQ-STY-13).
	pattern string
}

// shellParts is what a rendered fragment hands to the document shell.
type shellParts struct {
	head  string
	props HeadProps
}

type runtimeNeedsKey struct{}

// withRuntimeNeeds installs a recorder on the request. RenderRequest fills
// it, the app reads it before the response flushes (NFR-04).
func withRuntimeNeeds(r *http.Request) (*http.Request, *runtimeNeeds) {
	needs := &runtimeNeeds{}
	return r.WithContext(context.WithValue(r.Context(), runtimeNeedsKey{}, needs)), needs
}

// runtimeNeedsOf returns the recorder of the request, or nil.
func runtimeNeedsOf(r *http.Request) *runtimeNeeds {
	if r == nil {
		return nil
	}
	needs, _ := r.Context().Value(runtimeNeedsKey{}).(*runtimeNeeds)
	return needs
}

// scanRuntimeNeeds walks a page and records the markers its elements carry
// (NFR-04). A section of gx.Await waits for its value with the request r.
func scanRuntimeNeeds(r *http.Request, n Node) runtimeNeeds {
	var needs runtimeNeeds
	// mark records the markers of one element.
	mark := func(name string, attrs Attrs) {
		switch name {
		case "html":
			needs.ownDocument = true
		case islandElement:
			needs.island = true
		}
		for _, a := range attrs {
			if a.Key == "data-gx-theme" {
				needs.theme = true
			}
			if a.Key == "data-signals" {
				needs.signals = true
			}
			// The island loader also loads the module of an imported
			// web component (REQ-ISL-09).
			if a.Key == "data-gx-module" {
				needs.island = true
			}
			if a.Key == toolAttr {
				needs.tool = true
			}
			if a.Key == "data-gx-slot" {
				needs.nav = true
			}
			if a.Key == topicAttr {
				needs.topic = true
			}
			if a.Key == "data-gx-form" || a.Key == "data-gx-validate-url" {
				needs.form = true
			}
			switch {
			case adapterMarker(a.Key):
				needs.adapter = true
				needs.core = true
			case interactiveMarker(a.Key):
				needs.adapter = true
				needs.core = true
			case behaviorMarker(a.Key):
				needs.core = true
			case slices.Contains(moduleMarkers.behavior, a.Key):
				needs.behavior = true
			case slices.Contains(moduleMarkers.tabs, a.Key):
				needs.tabs = true
			case slices.Contains(moduleMarkers.toast, a.Key):
				needs.toast = true
			case slices.Contains(moduleMarkers.overlay, a.Key):
				needs.overlay = true
			}
		}
	}
	var walk func(Node)
	walk = func(n Node) {
		switch t := n.(type) {
		case fragNode:
			for _, c := range t {
				walk(c)
			}
		case rawNode:
			// Highlighted code frames are raw and carry the copy
			// button; trusted raw HTML may carry other Gx markers.
			if strings.Contains(string(t), "data-gx-") {
				needs.core = true
			}
		case *elNode:
			mark(t.name, t.attrs)
			for _, c := range t.children {
				walk(c)
			}
		case *openNode:
			// The open tag of a template value: an element with a
			// marker always has its attributes as a dynamic value.
			mark(t.name, t.attrs)
		case *tmplNode:
			for _, d := range t.dyn() {
				walk(d)
			}
		case *tmplElNode:
			for _, d := range t.inner() {
				walk(d)
			}
		case *awaitNode:
			// The render waits for the value and writes its view
			// (REQ-RTE-12).
			walk(t.resolve(r))
		}
	}
	walk(n)
	return needs
}

// adapterMarker reports whether an attribute activates the hypermedia
// adapter: the attributes the client expression transpiler emits
// (REQ-ACT-07).
func adapterMarker(key string) bool {
	switch key {
	case "data-signals", "data-bind", "data-show", "data-text", "data-init", invokeKey, onKey, clientKey:
		return true
	}
	for _, prefix := range []string{"data-on", "data-attr:", "data-class:"} {
		if strings.HasPrefix(key, prefix) {
			return true
		}
	}
	return false
}

// interactiveMarker reports whether an attribute makes a page talk to the
// server: a form, live validation or layout-aware navigation. The answer
// arrives as patches, so the adapter joins the page too (REQ-RTE-12,
// REQ-FRM-05).
func interactiveMarker(key string) bool {
	switch key {
	case "data-gx-slot", "data-gx-form", "data-gx-validate", "data-gx-validate-url":
		return true
	}
	return false
}

// behaviorMarker reports whether an attribute activates a page-shell
// behaviour of the core runtime (REQ-CNT-05, REQ-CNT-06, REQ-CNT-07).
func behaviorMarker(key string) bool {
	switch key {
	case "data-gx-copy", "data-gx-theme", "data-gx-menu",
		"data-gx-search", "data-gx-search-open", "data-gx-search-close",
		"data-gx-search-form", "data-gx-search-input", "data-gx-search-results",
		"data-gx-search-src", "data-gx-toc", "data-gx-toc-target", "data-gx-goto":
		return true
	}
	return false
}

// moduleMarkers holds the attributes that make a page load one behaviour
// module (REQ-REG-07), by the name of its file. The server adds the script
// of the module to a page with one of them, and the core runtime imports the
// module when a patch or a morph navigation brings the first one. The list
// of runtime/js/gx.ts must be the same; a test compares them. The docs kit
// tabs carry the tabs markers (REQ-CNT-05). The overlay markers are placed
// content, a sub-menu and the area of a context menu.
var moduleMarkers = struct{ behavior, tabs, toast, overlay []string }{
	behavior: []string{"data-gx-behavior", "data-gx-roving", "data-gx-roving-item", "data-gx-trap", "data-gx-dismiss", "data-gx-open", "data-gx-close"},
	tabs:     []string{"data-gx-tabs", "data-gx-tab", "data-gx-tab-item", "data-gx-tab-panel"},
	toast:    []string{"data-gx-toaster"},
	overlay:  []string{"data-gx-place", "data-gx-sub", "data-gx-contextmenu"},
}
