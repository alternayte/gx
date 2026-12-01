package gx

import (
	"bytes"
	"net/http"
)

// Meta is one meta tag in the head (REQ-RTE-11).
type Meta struct {
	Name     string `json:"name,omitempty"`
	Property string `json:"property,omitempty"`
	Content  string `json:"content,omitempty"`
}

// Link is one link tag in the head. Two links merge when they have the same
// Rel and Href; a canonical or a manifest link merges by its Rel, as a page
// has one of each (REQ-RTE-11). A font preload has the Rel "preload", the As
// "font", the Type of the font file and the CrossOrigin "anonymous".
type Link struct {
	Rel  string `json:"rel,omitempty"`
	Href string `json:"href,omitempty"`
	// As is the kind of file of a preload, for example "font".
	As string `json:"as,omitempty"`
	// Type is the media type of the file, for example "font/woff2".
	Type string `json:"type,omitempty"`
	// CrossOrigin is the crossorigin attribute: "anonymous" or
	// "use-credentials". A font preload needs it.
	CrossOrigin string `json:"crossOrigin,omitempty"`
}

// HeadProps is the props of the gx.Head component.
type HeadProps struct {
	Title string `json:"title,omitempty"`
	Meta  []Meta `json:"meta,omitempty"`
	Links []Link `json:"links,omitempty"`
	// Lang, HtmlClass and BodyClass set attributes of the document shell.
	// The deepest value wins; Lang defaults to "en".
	Lang      string `json:"lang,omitempty"`
	HtmlClass string `json:"htmlClass,omitempty"`
	BodyClass string `json:"bodyClass,omitempty"`
}

// Head marks the head of a page or layout. The deepest title wins and the
// other tags merge.
func Head(p HeadProps) Node { return headNode(p) }

type headNode HeadProps

func (headNode) node() {}

// renderState carries the merged head through one render.
type renderState struct {
	head        HeadProps
	hasHead     bool
	titleDepth  int
	langDepth   int
	htmlDepth   int
	bodyDepth   int
	headWritten bool
	requestURI  string
	// request selects the adapter that writes the action invocations of
	// the render (REQ-PLG-04).
	request    *http.Request
	adapter    Adapter
	adapterSet bool
	// nonce is the CSP nonce every script element gets (SI-11).
	nonce string
	// keepSignals is true for the reload of a dev build: the first values
	// of the signals then do not replace the values in the browser
	// (REQ-DEV-03).
	keepSignals bool
	// widget is true when the render is for a widget: a client attribute
	// is then data and not the text of the adapter (SI-15).
	widget    bool
	widgetSet bool
	// hashes is true for a render with a request: each fragment element
	// gets the hash of its content (REQ-ACT-15).
	hashes bool
	// frags holds the fragments whose content the render writes now.
	frags []*openFragmentState
	// record, when set, gets each fragment of the render (c.Update).
	record *[]fragmentRecord
	// stable is true for the render of the hash of a layout
	// (REQ-RTE-12): it writes no flash toast, and the state holds no
	// nonce and no request URI, so equal data gives equal bytes.
	stable bool
	// sections, when set, gets each section of a gx.Await, and the
	// section shows its fallback: the page frame of a morph navigation
	// (REQ-RTE-12).
	sections *awaitSections
	// awaits counts the sections of each Defer call of the render.
	awaits map[string]int
}

// HeadOf returns the merged head of a node tree (REQ-RTE-11, REQ-RTE-12).
func HeadOf(n Node) HeadProps {
	st := &renderState{}
	collectHead(n, st, 1)
	return st.head
}

// collectHead merges every head node of the tree, deepest title first.
func collectHead(n Node, st *renderState, depth int) {
	switch t := n.(type) {
	case headNode:
		mergeHead(st, HeadProps(t), depth)
	case fragNode:
		for _, c := range t {
			collectHead(c, st, depth)
		}
	case *elNode:
		for _, c := range t.children {
			collectHead(c, st, depth+1)
		}
	case *tmplNode:
		// The template says how many elements are around each value.
		for i, d := range t.dyn() {
			collectHead(d, st, depth+t.t.depth[i])
		}
	case *tmplElNode:
		for i, d := range t.inner() {
			collectHead(d, st, depth+t.depthOf(i))
		}
	}
}

func mergeHead(st *renderState, p HeadProps, depth int) {
	if !st.hasHead {
		st.head, st.hasHead, st.titleDepth = p, true, depth
		st.langDepth, st.htmlDepth, st.bodyDepth = depth, depth, depth
		return
	}
	if p.Lang != "" && depth >= st.langDepth {
		st.head.Lang, st.langDepth = p.Lang, depth
	}
	if p.HtmlClass != "" && depth >= st.htmlDepth {
		st.head.HtmlClass, st.htmlDepth = p.HtmlClass, depth
	}
	if p.BodyClass != "" && depth >= st.bodyDepth {
		st.head.BodyClass, st.bodyDepth = p.BodyClass, depth
	}
	if p.Title != "" && depth >= st.titleDepth {
		st.head.Title, st.titleDepth = p.Title, depth
	}
	for _, m := range p.Meta {
		st.head.Meta = mergeMeta(st.head.Meta, m)
	}
	for _, l := range p.Links {
		st.head.Links = mergeLink(st.head.Links, l)
	}
}

func mergeMeta(list []Meta, m Meta) []Meta {
	key := m.Name
	if key == "" {
		key = "#" + m.Property
	}
	for i, cur := range list {
		curKey := cur.Name
		if curKey == "" {
			curKey = "#" + cur.Property
		}
		if curKey == key {
			list[i] = m
			return list
		}
	}
	return append(list, m)
}

// mergeLink puts a link in the list. It takes the place of a link with the
// same rel and href, or of the canonical or the manifest link.
func mergeLink(list []Link, l Link) []Link {
	byRel := l.Rel == "canonical" || l.Rel == "manifest"
	for i, cur := range list {
		if cur.Rel == l.Rel && (byRel || cur.Href == l.Href) {
			list[i] = l
			return list
		}
	}
	return append(list, l)
}

func renderHead(b *bytes.Buffer, st *renderState) {
	if st.head.Title != "" {
		renderNode(b, El("title", nil, Text(st.head.Title)), st)
	}
	for _, m := range st.head.Meta {
		var attrs Attrs
		if m.Name != "" {
			attrs = append(attrs, Attr{Key: "name", Value: m.Name})
		}
		if m.Property != "" {
			attrs = append(attrs, Attr{Key: "property", Value: m.Property})
		}
		attrs = append(attrs, Attr{Key: "content", Value: m.Content})
		renderNode(b, El("meta", attrs), st)
	}
	for _, l := range st.head.Links {
		attrs := Attrs{
			{Key: "rel", Value: l.Rel},
			{Key: "href", Value: l.Href, Kind: AttrURL},
		}
		if l.As != "" {
			attrs = append(attrs, Attr{Key: "as", Value: l.As})
		}
		if l.Type != "" {
			attrs = append(attrs, Attr{Key: "type", Value: l.Type})
		}
		if l.CrossOrigin != "" {
			attrs = append(attrs, Attr{Key: "crossorigin", Value: l.CrossOrigin})
		}
		renderNode(b, El("link", attrs), st)
	}
}
