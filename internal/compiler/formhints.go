package compiler

import "strings"

// formHints returns the hints of gx check on forms (REQ-FRM-03): a form of a
// route type with no key field that renders in a loop (GX2023), and an input
// of type password with a value (GX2024). They do not fail a check: the
// first is a defect only when two rows render, and the render drops the
// value of the second.
func (l *loader) formHints(res *typesResult, dirs []string) []Diagnostic {
	var out []Diagnostic
	memo := map[*File]string{}
	for _, dir := range dirs {
		p := l.load(dir)
		for _, name := range sortedFileNames(p.Files) {
			f := p.Files[name]
			walkElements(f.Body, func(el *Element) {
				if d, ok := passwordValue(res, f, el); ok {
					out = append(out, d)
				}
			})
			walkNodes(f.Body, func(n Node) {
				c, ok := n.(*Control)
				if !ok || c.Kind != "for" {
					return
				}
				walkElements(c.Body, func(el *Element) {
					route := res.unkeyedForm(el)
					if route == "" {
						if qual, cname, ok := componentTag(el.Name); ok {
							comp, childPkg, _ := resolveComponent(l, p, f, qual, cname)
							route = l.componentForm(res, childPkg, comp, memo, map[*File]bool{})
						}
					}
					if route == "" {
						return
					}
					out = append(out, Diagnostic{
						Code: CodeFormKey, File: f.File, Line: el.At.Line, Col: el.At.Col, Hint: true,
						Msg: "a form of " + Quoted(route) + " renders in a loop, and the route type has no key field: each form gets the same ids",
						Fix: "add the tag gx:\"key\" to a field of " + Quoted(route) + " that is different for each form, such as ID string",
					})
				})
			})
		}
	}
	return out
}

// unkeyedForm returns the name of the route type of a form element that
// spreads the Attrs of a form value whose route type has no key field, or "".
func (r *typesResult) unkeyedForm(el *Element) string {
	for i := range el.Attrs {
		src, ok := r.spreadOf[&el.Attrs[i]]
		if !ok || src.form == "" {
			continue
		}
		if def := r.routeDefs[src.form]; def != nil && def.form && def.key == "" {
			return def.name
		}
	}
	return ""
}

// componentForm returns the route type of the first form with no key field
// in a component or in a component that it uses, or "".
func (l *loader) componentForm(res *typesResult, pkg *Package, comp *Component, memo map[*File]string, seen map[*File]bool) string {
	if comp == nil || comp.File == nil {
		return ""
	}
	if v, ok := memo[comp.File]; ok {
		return v
	}
	if seen[comp.File] {
		return ""
	}
	seen[comp.File] = true
	defer delete(seen, comp.File)
	found := ""
	walkElements(comp.File.Body, func(el *Element) {
		if found != "" {
			return
		}
		if found = res.unkeyedForm(el); found != "" {
			return
		}
		if qual, name, ok := componentTag(el.Name); ok {
			child, childPkg, _ := resolveComponent(l, pkg, comp.File, qual, name)
			found = l.componentForm(res, childPkg, child, memo, seen)
		}
	})
	memo[comp.File] = found
	return found
}

// passwordValue returns the hint of an input with type="password" that has a
// value attribute or spreads a form field: the render never writes the
// value of a password input.
func passwordValue(res *typesResult, f *File, el *Element) (Diagnostic, bool) {
	if el.Name != "input" {
		return Diagnostic{}, false
	}
	password := false
	var at *Attr
	for i := range el.Attrs {
		a := &el.Attrs[i]
		switch {
		case a.Kind == AttrString && strings.EqualFold(a.Name, "type"):
			password = strings.EqualFold(a.Value, "password")
		case strings.EqualFold(a.Name, "value") && (a.Kind == AttrString || a.Kind == AttrExpr):
			at = a
		case a.Kind == AttrSpread && res.spreadOf[a].field:
			at = a
		}
	}
	if !password || at == nil {
		return Diagnostic{}, false
	}
	return Diagnostic{
		Code: CodePasswordValue, File: f.File, Line: at.At.Line, Col: at.At.Col, Hint: true,
		Msg: "an input of type password gets no value: the render drops the value of the attribute or of the spread",
		Fix: "remove the value attribute; the spread of a form field still gives the name and the id",
	}, true
}
