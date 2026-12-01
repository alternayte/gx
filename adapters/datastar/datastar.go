// Package datastar adapts Gx to the Datastar hypermedia library through the
// public gx.Adapter hook (REQ-PLG-04, DR-04). It imports only the public Gx
// API, the standard library and the official Datastar Go SDK.
package datastar

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"strings"

	"github.com/alternayte/gx"
	sdk "github.com/starfederation/datastar-go/datastar"
)

// Version is the pinned Datastar browser runtime version (SI-10).
const Version = "v1.0.4"

// bundleSHA256 is the SHA-256 of the pinned browser runtime. A mismatch
// stops the build (SI-10).
const bundleSHA256 = "727844adfc825ee651fb93c544a2a739986f9a21820a94524b35f0cac470cf91"

//go:embed datastar.js
var bundle []byte

type adapter struct{}

// Adapter returns the Datastar adapter for gx.Config.Adapter.
func Adapter() gx.Adapter { return adapter{} }

func (adapter) Name() string  { return "datastar" }
func (adapter) Signals() bool { return true }

// Streams reports that the answer is a stream of frames: one answer of a
// morph navigation holds the pending view, the page and each deferred
// section (REQ-RTE-12).
func (adapter) Streams() bool { return true }

// Runtime returns the scripts every page needs (request lifecycle step 6).
// The Gx runtime script comes from package gx.
func (adapter) Runtime() gx.Node {
	base := gx.BasePath()
	return gx.El("script", gx.Attrs{
		{Key: "type", Value: "module"},
		{Key: "src", Value: base + "/_gx/datastar.js", Kind: gx.AttrURL},
		{Key: "data-gx-adapter", Value: "datastar"},
	})
}

// Assets returns the browser runtime files served under /_gx/.
func (adapter) Assets() map[string][]byte {
	check := sha256.Sum256(bundle)
	if got := hex.EncodeToString(check[:]); got != bundleSHA256 {
		panic("datastar: browser runtime hash mismatch: " + got)
	}
	return map[string][]byte{
		"datastar.js": bundle,
	}
}

// Respond writes the patched answer as Datastar SSE events.
func (adapter) Respond(w http.ResponseWriter, r *http.Request, res *gx.Response) error {
	if res.Status >= 400 {
		// Datastar reads the events on an error status too, so the
		// toast still arrives (REQ-ACT-10).
		h := w.Header()
		h.Set("Content-Type", "text/event-stream")
		h.Set("Cache-Control", "no-cache")
		w.WriteHeader(res.Status)
	}
	sse := sdk.NewSSE(w, r)
	for _, p := range res.Patches {
		switch t := p.(type) {
		case gx.ElementPatch:
			// Target is a CSS selector: "#id" or "[data-gx-slot=...]".
			opts := []sdk.PatchElementOption{sdk.WithSelector(t.Target)}
			switch t.Mode {
			case gx.ModeInner:
				opts = append(opts, sdk.WithModeInner())
			case gx.ModeAppend:
				opts = append(opts, sdk.WithModeAppend())
			case gx.ModePrepend:
				opts = append(opts, sdk.WithModePrepend())
			case gx.ModeReplace:
				opts = append(opts, sdk.WithModeReplace())
			case gx.ModeRemove:
				opts = append(opts, sdk.WithModeRemove())
			}
			if t.Transition {
				opts = append(opts, sdk.WithViewTransitions())
			}
			if err := sse.PatchElements(gx.StringRequest(r, t.Node), opts...); err != nil {
				return err
			}
		case gx.EventPatch:
			// A domain event (REQ-ISL-17). Datastar has no event of the
			// server, so the answer adds one hidden element whose load
			// expression dispatches the event and removes the element.
			el, err := eventElement(t)
			if err != nil {
				return err
			}
			if err := sse.PatchElements(el, sdk.WithSelector("body"), sdk.WithModeAppend()); err != nil {
				return err
			}
		case gx.SignalPatch:
			value := scopeObject(t.Scope, t.Signals)
			data, err := json.Marshal(value)
			if err != nil {
				return err
			}
			if err := sse.PatchSignals(data); err != nil {
				return err
			}
		case gx.RedirectPatch:
			if err := sse.Redirect(t.URL); err != nil {
				return err
			}
		case gx.ToastPatch:
			// Append, so the toaster region keeps its id for the next
			// toast (REQ-REG-11). A toast with an ID carries it as its
			// element id, and the behaviour runtime puts it in the place
			// of the earlier toast with that id. The pinned Datastar
			// logs a warning for every selector with no match, so the
			// adapter does not send a replace that can miss.
			if err := sse.PatchElements(gx.StringRequest(r, gx.RenderToast(r, t)), sdk.WithSelectorID("gx-toaster"), sdk.WithModeAppend()); err != nil {
				return err
			}
		}
	}
	if res.Pending {
		// The navigation module shows the frames before this mark as
		// the pending view, for at least the time in its data. The
		// page frame follows (REQ-RTE-12).
		if _, err := fmt.Fprintf(w, "event: gx-pending\ndata: %d\n\n", res.PendingMin.Milliseconds()); err != nil {
			return err
		}
	}
	if res.Navigate && res.Head != nil {
		// The Gx runtime reads gx-head and merges title, meta and link
		// tags (REQ-RTE-12).
		data, err := json.Marshal(res.Head)
		if err != nil {
			return err
		}
		if _, err := fmt.Fprintf(w, "event: gx-head\ndata: %s\n\n", data); err != nil {
			return err
		}
	}
	return nil
}

// Invoke returns the data-on:click attribute that calls the Datastar action
// of the method. The scope travels in the Gx-Scope header (REQ-ACT-03).
func (a adapter) Invoke(method, url, scope string) gx.Attr {
	return a.invoke(method, url, scope, false)
}

// invoke writes the call of the action. once is true for an optimistic
// update: Datastar then does not send a failed request again, because the
// runtime puts the signals back at the first failure (REQ-ACT-18).
func (adapter) invoke(method, url, scope string, once bool) gx.Attr {
	var fn string
	switch method {
	case "GET":
		fn = "@get"
	case "POST":
		fn = "@post"
	case "PUT":
		fn = "@put"
	case "PATCH":
		fn = "@patch"
	case "DELETE":
		fn = "@delete"
	default:
		return gx.Attr{}
	}
	// The URL and the scope hold server values, such as an instance key.
	// Each one is a JavaScript string literal with escapes (SI-05). The
	// header Gx-Action marks a request that Gx wrote: the runtime loads a
	// page answer of such a request in full, and leaves the answer of a
	// hand-written action to Datastar (REQ-ACT-09).
	headers := "'Gx-Action': '1'"
	if scope != "" {
		headers += ", 'Gx-Scope': " + jsString(scope)
	}
	opts := []string{"headers: {" + headers + "}"}
	if once {
		opts = append(opts, "retryMaxCount: 0")
	}
	value := fn + "(" + jsString(url) + ", {" + strings.Join(opts, ", ") + "})"
	return gx.Attr{Key: "data-on:click", Value: value}
}

// On returns the data-on attribute of an action invocation on an event,
// with the Datastar modifiers (REQ-ACT-08).
func (a adapter) On(inv gx.Invocation) []gx.Attr {
	call := a.invoke(inv.Method, inv.URL, inv.Scope, inv.Optimistic)
	if call.Key == "" {
		return nil
	}
	key := "data-on:" + inv.Event
	switch inv.Event {
	case "load":
		key = "data-init"
	case "visible":
		key = "data-on-intersect"
	case "interval":
		key = "data-on-interval"
		if inv.Every != "" {
			key += "__duration." + inv.Every
		}
	case "topic":
		// The topic module dispatches gx-topic on the element when its
		// topic changes (REQ-ACT-22).
		key = "data-on:gx-topic"
	}
	for _, mod := range inv.Mods {
		key += "__" + mod.Name
		if mod.Value != "" {
			key += "." + mod.Value
		}
	}
	value := pend(inv) + call.Value
	if inv.Polled() {
		// The runtime dispatches gx-tick on each element with
		// data-gx-tick when the page shows again (REQ-ACT-11).
		return []gx.Attr{{Key: key, Value: value}, {Key: "data-on:gx-tick", Value: value}, {Key: "data-gx-tick", Value: ""}}
	}
	return []gx.Attr{{Key: key, Value: value}}
}

// pend returns the guard that starts the expression of a user event: the
// runtime marks the element with aria-busy after 100 ms, and with a request
// of the element in flight the guard of a click, a double click or a submit
// is false, so the action does not run. The runtime clears the mark on the
// datastar-fetch event finished of the last request of the element. Each
// other user event, and a concurrent invocation, gets the mark and no
// guard: Datastar cancels the earlier request, and the newest wins. A poll
// gets the guard of __gx.tick and no mark: a tick does not run while the
// page is hidden or while the request of the last tick is open
// (REQ-ACT-11). Each other background event gets neither.
func pend(inv gx.Invocation) string {
	switch {
	case inv.Polled():
		return "__gx.tick(el)&&"
	case inv.Background():
		return ""
	case !inv.Guarded():
		return "__gx.pend(el,1)&&"
	}
	return "__gx.pend(el)&&"
}

// ReadSignals decodes the request signals, adapter-native, into dst.
func (adapter) ReadSignals(r *http.Request, dst any) error {
	return sdk.ReadSignals(r, dst)
}

// scopeObject nests v under the dotted scope path (REQ-ACT-06). An empty
// scope returns v unchanged.
func scopeObject(scope string, v any) any {
	if scope == "" {
		return v
	}
	parts := strings.Split(scope, ".")
	var out any = v
	for i := len(parts) - 1; i >= 0; i-- {
		if parts[i] == "" {
			continue
		}
		out = map[string]any{parts[i]: out}
	}
	return out
}

var _ gx.Adapter = adapter{}

// jsString returns s as a JavaScript string literal in single quotes. The
// literal cannot end early and cannot hold a line break. The renderer
// escapes the attribute for HTML.
func jsString(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 2)
	b.WriteByte('\'')
	for _, r := range s {
		switch {
		case r == '\'' || r == '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case r < 0x20 || r == 0x2028 || r == 0x2029:
			fmt.Fprintf(&b, "\\u%04x", r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('\'')
	return b.String()
}

// eventElement returns the element that dispatches a domain event. The
// event goes to the root element of the component instance that invoked the
// action, or to the document when the component has no instance scope. It
// bubbles.
func eventElement(p gx.EventPatch) (string, error) {
	detail, err := json.Marshal(p.Detail)
	if err != nil {
		return "", err
	}
	target := "document"
	if p.Scope != "" {
		selector := `[data-gx-instance="` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(p.Scope) + `"]`
		target = "(document.querySelector(" + jsString(selector) + ")||document)"
	}
	expr := target + ".dispatchEvent(new CustomEvent(" + jsString(p.Name) + ",{bubbles:true,detail:" + string(detail) + "}));el.remove()"
	// Datastar reads $name as a signal and @name( as an action in the
	// text of an expression. The detail is data: neither sign stays in it
	// as a character.
	expr = strings.NewReplacer("$", `\u0024`, "@", `\u0040`).Replace(expr)
	return `<span hidden data-init="` + html.EscapeString(expr) + `"></span>`, nil
}
