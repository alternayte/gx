package gx

import (
	"net/http"
	"strings"
)

// Navigation selects how a link between two pages with a shared layout
// loads (REQ-RTE-12).
type Navigation uint8

const (
	// FullNavigation loads every link as a full page.
	FullNavigation Navigation = iota
	// MorphNavigation fetches only the slot of the deepest shared layout.
	MorphNavigation
)

// PrefetchMode selects when a link of a morph navigation loads its page
// before the click (REQ-RTE-12). The attribute data-gx-prefetch="hover",
// "viewport" or "none" on a link overrides the mode of the app.
type PrefetchMode uint8

const (
	// PrefetchNone loads a page only when the user clicks its link.
	PrefetchNone PrefetchMode = iota
	// PrefetchHover loads a page 100 ms after the pointer or the focus
	// comes to its link, or after a touch on the link.
	PrefetchHover
	// PrefetchViewport loads a page when its link comes into the viewport.
	PrefetchViewport
)

// navSetting is one option of Nav: KeepFocus or a Prefetch mode. Bit 0 is
// KeepFocus; the bits above it hold the PrefetchMode.
type navSetting uint8

// KeepFocus is an option of Nav. After a morph navigation, focus stays where
// it is and no live region announces the new page (REQ-RTE-12).
const KeepFocus navSetting = 1

// Prefetch is an option of Nav. It sets when the links of the pages load
// their page before the click (REQ-RTE-12). The runtime keeps each answer
// for 10 s, and a write request clears the answers that it keeps.
func Prefetch(mode PrefetchMode) navSetting { return navSetting(mode) << 1 }

// Nav sets the navigation mode of the routes that follow it in a Group
// (REQ-RTE-12). KeepFocus and Prefetch are options of MorphNavigation, for
// example gx.Nav(gx.MorphNavigation, gx.KeepFocus,
// gx.Prefetch(gx.PrefetchHover)). Nav panics when it gets an option with
// FullNavigation.
func Nav(mode Navigation, opts ...navSetting) navOption {
	o := navOption{mode: mode}
	for _, s := range opts {
		if mode != MorphNavigation {
			panic("gx: gx.KeepFocus and gx.Prefetch need gx.Nav(gx.MorphNavigation, ...)")
		}
		if s&KeepFocus != 0 {
			o.keepFocus = true
		}
		if m := PrefetchMode(s >> 1); m != PrefetchNone {
			o.prefetch = m
		}
	}
	return o
}

// navOption is the navigation of the routes of a Group and its options.
type navOption struct {
	mode      Navigation
	keepFocus bool
	prefetch  PrefetchMode
}

// slotNode is the layout slot a partial navigation patches. The
// display:contents keeps the layout's own box model. The slot carries the
// options of the navigation, so the runtime reads them from the page
// (REQ-RTE-12).
func slotNode(id string, nav navOption, children Node) Node {
	attrs := Attrs{
		{Key: "data-gx-slot", Value: id},
		{Key: "style", Value: "display:contents"},
	}
	if nav.keepFocus {
		attrs = append(attrs, Attr{Key: "data-gx-keep-focus", Value: ""})
	}
	switch nav.prefetch {
	case PrefetchHover:
		attrs = append(attrs, Attr{Key: "data-gx-prefetch", Value: "hover"})
	case PrefetchViewport:
		attrs = append(attrs, Attr{Key: "data-gx-prefetch", Value: "viewport"})
	}
	return El("div", attrs, children)
}

// chainLoader is a handler that can load its layout chain for a partial
// navigation.
type chainLoader interface {
	loadChain(*Ctx) (Node, []any, error)
	layoutIDs() []string
	wrapFrom(Node, []any, int) Node
}

// navHandler answers a click between two pages that share a layout with a
// slot patch instead of a full page (REQ-RTE-12).
type navHandler struct {
	inner   Handler
	layouts bool
}

func (h *navHandler) Pattern() string { return h.inner.Pattern() }

func (h *navHandler) hasStatic() bool {
	if sp, ok := h.inner.(interface{ hasStatic() bool }); ok {
		return sp.hasStatic()
	}
	return false
}

func (h *navHandler) staticInputs() ([]any, error) {
	if sp, ok := h.inner.(interface{ staticInputs() ([]any, error) }); ok {
		return sp.staticInputs()
	}
	return nil, nil
}

func (h *navHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	chain, ok := h.inner.(chainLoader)
	if !ok || r.Header.Get("Gx-Nav") == "" {
		h.inner.ServeHTTP(w, r)
		return
	}
	ctx := &Ctx{W: w, R: r}
	page, props, err := chain.loadChain(ctx)
	if err != nil {
		renderError(w, r, err)
		return
	}
	serverIDs := chain.layoutIDs()
	clientIDs := splitLayouts(r.Header.Get("Gx-Layouts"))
	common := commonPrefix(serverIDs, clientIDs)
	if hasRouteSheets() {
		// The runtime links the stylesheet of this page before it
		// applies the patch, in the place of the stylesheet of the page
		// of now (REQ-STY-13).
		w.Header().Set("Gx-Sheet", stylesheetURL(r.Pattern))
	}
	if len(serverIDs) > 0 && common == 0 {
		// No shared layout: fall back to a full load (REQ-RTE-12).
		w.Header().Set("Gx-Nav", "full")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_ = RenderRequest(w, r, chain.wrapFrom(page, props, 0))
		return
	}
	full := chain.wrapFrom(page, props, 0)
	head := HeadOf(full)
	subtree := chain.wrapFrom(page, props, common)
	res := &Response{Navigate: true, Head: &head}
	if common > 0 {
		res.Patches = append(res.Patches, ElementPatch{
			Mode:   ModeInner,
			Target: `[data-gx-slot="` + serverIDs[common-1] + `"]`,
			Node:   subtree,
		})
	} else {
		res.Patches = append(res.Patches, ElementPatch{Mode: ModeInner, Target: "body", Node: subtree})
	}
	adapter := AdapterOf(r)
	if adapter == nil {
		http.Error(w, "gx: navigation needs an adapter", http.StatusInternalServerError)
		return
	}
	if err := adapter.Respond(w, r, res); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

// splitLayouts parses the comma list a client sends back.
func splitLayouts(header string) []string {
	if header == "" {
		return nil
	}
	var out []string
	for _, part := range strings.Split(header, ",") {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

// commonPrefix returns the number of equal leading entries.
func commonPrefix(a, b []string) int {
	n := 0
	for n < len(a) && n < len(b) && a[n] == b[n] {
		n++
	}
	return n
}
