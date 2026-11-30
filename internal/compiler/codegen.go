package compiler

import (
	"bytes"
	"fmt"
	"go/ast"
	goparser "go/parser"
	goprinter "go/printer"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/alternayte/gx/internal/onevent"
)

// Generate generates Go source for every .gx file under root. The result maps
// each generated file path to its source. It returns diagnostics instead when
// any check fails.
func Generate(root string) (map[string][]byte, []Diagnostic) {
	files, diags, _, _, _ := generate(root, nil)
	return files, diags
}

// generate is Generate with the analysis pieces returned, for the
// incremental Session (NFR-05). overlay holds in-memory input files
// (REQ-DEV-08).
func generate(root string, overlay map[string][]byte) (map[string][]byte, []Diagnostic, *typesResult, *loader, []string) {
	root = absoluteRoot(root)
	l := newLoader()
	l.overlay = overlay
	dirs := collectDirs(root)
	var diags []Diagnostic
	for _, dir := range dirs {
		diags = append(diags, l.checkDir(dir)...)
	}
	res, tdiags := l.analyze(root, dirs)
	diags = append(diags, tdiags...)
	if len(diags) > 0 {
		sortDiags(diags)
		return nil, diags, res, l, dirs
	}
	out := map[string][]byte{}
	for _, dir := range dirs {
		p := l.load(dir)
		for base, f := range p.Files {
			src, gdiags := generateFile(l, p, base, f, res)
			if len(gdiags) > 0 {
				diags = append(diags, gdiags...)
				continue
			}
			out[filepath.Join(dir, base+"_gx.go")] = src
		}
	}
	for path, src := range res.routeFiles {
		out[path] = src
	}
	for isl, code := range res.islands {
		out[isl.goOutputPath()] = code.goSrc
		out[isl.propsOutputPath()] = code.tsSrc
	}
	for path, src := range renderContentBodies(res.collections) {
		out[path] = src
	}
	for path, src := range renderSymbols(root, dirs, l, res) {
		out[path] = src
	}
	out[classesFilePath(root)] = classesBytes(collectClasses(dirs, l, res.pkgs))
	out[filepath.Join(root, widgetClassesPath)] = widgetClassesBytes(l.widgetClasses(res, root))
	out[filepath.Join(root, routeClassesPath)] = routeClassesBytes(l.routeClasses(res, root))
	out[galleryFilePath(root)] = renderGallery(root, dirs, l, res.pkgs)
	if len(diags) > 0 {
		sortDiags(diags)
		return nil, diags, res, l, dirs
	}
	return out, nil, res, l, dirs
}

// Stale returns GX1002 for every .gx file whose generated file is missing or
// out of date (REQ-AUT-18).
func Stale(root string) []Diagnostic {
	files, diags := Generate(root)
	if len(diags) > 0 {
		// The check reports most of these too. The generator alone finds a
		// value that cannot render (GX2013), so they are not dropped.
		return diags
	}
	return staleFiles(files)
}

// staleFiles returns GX1002 for each generated file that differs from the
// file on the disk.
func staleFiles(files map[string][]byte) []Diagnostic {
	paths := make([]string, 0, len(files))
	for path := range files {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	var out []Diagnostic
	for _, path := range paths {
		base, isGo := strings.CutSuffix(path, "_gx.go")
		if !isGo {
			var isProps bool
			if base, isProps = strings.CutSuffix(path, ".props.ts"); !isProps {
				continue
			}
		}
		if onDisk, err := os.ReadFile(path); err == nil && bytes.Equal(onDisk, files[path]) {
			continue
		}
		// A component file names its .gx source and the files of an island
		// name its .ts source. A route file, the content renderer and the
		// gallery have no such source, so they name the generated file.
		source := path
		for _, ext := range []string{".gx", ".ts"} {
			if _, err := os.Stat(base + ext); err == nil && (isGo || ext == ".ts") {
				source = base + ext
				break
			}
		}
		out = append(out, Diagnostic{
			Code: CodeStale,
			File: source,
			Line: 1,
			Col:  1,
			Msg:  "generated code is missing or stale; run gx generate",
		})
	}
	return out
}

type gen struct {
	l     *loader
	res   *typesResult
	pkg   *Package
	file  *File
	name  string
	b     bytes.Buffer
	ind   int
	nest  int
	diags []Diagnostic
	// sites numbers the component calls of the file (callSite).
	sites map[*Element]int

	// extra holds the imports that a prop default of another package
	// needs at a call site: qualifier to import path.
	extra map[string]string

	// scoped reports whether this component carries a signal instance
	// key (REQ-ACT-06).
	scoped bool
	// rootEl is the first top-level element, which carries data-signals.
	rootEl *Element
	// inFragment and fragKey give the instance key inside a fragment.
	inFragment bool
	fragKey    string
	// keyStack holds the key expressions of enclosing keyed elements.
	keyStack []string
	// tmpls holds the template variables of the file (DR-11).
	tmpls *tmplStore
}

// firstTopLevelElement returns the first element of a component body.
func firstTopLevelElement(ns []Node) *Element {
	for _, n := range ns {
		el, ok := n.(*Element)
		if !ok {
			continue
		}
		// A component tag such as <gx.Head> renders through its own
		// function and drops attributes it does not declare.
		if _, _, component := componentTag(el.Name); component {
			continue
		}
		return el
	}
	return nil
}

// hasProp reports whether the props block declares a field.
func hasProp(f *File, name string) bool {
	for _, p := range f.Props {
		if p.Name == name {
			return true
		}
	}
	return false
}

// posOf returns the .gx position of a probe site, or a zero Pos.
func posOf(n any) Pos {
	if p, ok := n.(interface{ Position() Pos }); ok {
		return p.Position()
	}
	return Pos{}
}

func generateFile(l *loader, p *Package, name string, f *File, res *typesResult) ([]byte, []Diagnostic) {
	g := &gen{l: l, res: res, pkg: p, file: f, name: name, tmpls: &tmplStore{prefix: name}}
	if comp, ok := p.component(name); ok {
		g.scoped = res.componentScoped(l, p, f, comp, map[*File]bool{})
	}
	g.rootEl = firstTopLevelElement(f.Body)
	g.write("// Code generated by gx. DO NOT EDIT.")
	g.write("")
	g.write("package %s", f.Package)
	g.write("")
	g.write("import (")
	g.ind++
	g.write("gx \"github.com/alternayte/gx\"")
	for _, im := range f.Imports {
		if importPath(im.Raw) == "github.com/alternayte/gx" {
			continue
		}
		g.write("%s", im.Raw)
	}
	g.write("%s", extraImportsMark)
	g.ind--
	g.write(")")
	g.write("")
	g.write("type %sProps struct {", name)
	g.ind++
	for _, fld := range f.Props {
		for _, line := range docLines(fld.Doc) {
			g.write("%s", strings.TrimRight("// "+line, " "))
		}
		g.write("%s %s", fld.Name, fld.Type)
	}
	if g.scoped && !hasProp(f, "GxKey") {
		// GxKey carries the instance key from the call site
		// (REQ-ACT-06). The compiler fills it; it is not written in
		// the props block.
		g.write("GxKey gx.Key")
	}
	g.ind--
	g.write("}")
	g.emitFormSetter(f, name)
	if len(f.Signals) > 0 {
		g.write("")
		g.write("type %sSignals struct {", name)
		g.ind++
		for _, fld := range f.Signals {
			// The JSON tag matches the signal name the client sees
			// (REQ-ACT-05).
			for _, line := range docLines(fld.Doc) {
				g.write("%s", strings.TrimRight("// "+line, " "))
			}
			g.write("%s %s `json:%s`", fld.Name, fld.Type, strconv.Quote(lowerFirst(fld.Name)))
		}
		g.ind--
		g.write("}")
	}
	g.write("")
	g.write("func %s(p %sProps) gx.Node {", name, name)
	g.ind++
	g.devHook(name, []string{"p"})
	g.emitBody(f.Body)
	g.ind--
	g.write("}")
	for _, el := range fragmentElements(f.Body) {
		g.write("")
		g.fragmentFunc(el)
	}
	g.emitShared()
	for _, decl := range g.tmpls.decls {
		g.write("")
		g.write("%s", decl)
	}
	src, err := fixImports(name+"_gx.go", g.withExtraImports())
	if err != nil {
		return nil, append(g.diags, Diagnostic{
			Code: CodeParse,
			File: f.File,
			Line: 1,
			Col:  1,
			Msg:  "cannot format generated code: " + err.Error(),
		})
	}
	return src, g.diags
}

// emitFormSetter writes the GxSetForm method of a view props struct when a
// prop holds a generated form value (REQ-FRM-03). A view can hold several
// form values: the method fills the prop whose type is the type of the value,
// so one view serves each of its forms. When two props have the same form
// type, the first one is filled.
func (g *gen) emitFormSetter(f *File, name string) {
	pt := g.res.propTypes[f]
	if pt == nil || g.res.formIface == nil {
		return
	}
	var cases []int
	for i := range f.Props {
		if i >= len(pt) || pt[i] == nil || !types.Implements(pt[i], g.res.formIface) {
			continue
		}
		dup := false
		for _, j := range cases {
			if types.Identical(pt[i], pt[j]) {
				dup = true
				break
			}
		}
		if !dup {
			cases = append(cases, i)
		}
	}
	if len(cases) == 0 {
		return
	}
	g.write("")
	g.write("// GxSetForm fills the form value prop of the type of v (REQ-FRM-03).")
	g.write("func (p *%sProps) GxSetForm(v gx.FormValue) {", name)
	g.ind++
	g.write("switch v := v.(type) {")
	for _, i := range cases {
		g.write("case %s:", f.Props[i].Type)
		g.ind++
		g.write("p.%s = v", f.Props[i].Name)
		g.ind--
	}
	g.write("default:")
	g.ind++
	g.write(`panic("gx: %sProps has no prop of the type of this form value")`, name)
	g.ind--
	g.write("}")
	g.ind--
	g.write("}")
}

func (g *gen) write(format string, args ...any) {
	if format != "" {
		g.b.WriteString(strings.Repeat("\t", g.ind))
		fmt.Fprintf(&g.b, format, args...)
	}
	g.b.WriteByte('\n')
}

func (g *gen) newBuilder() string {
	g.nest++
	return fmt.Sprintf("_b%d", g.nest)
}

func (g *gen) fail(n any, code, context string, format string, args ...any) {
	at := posOf(n)
	g.diags = append(g.diags, Diagnostic{
		Code: code,
		File: g.file.File,
		Line: at.Line,
		Col:  at.Col,
		Msg:  context + ": " + fmt.Sprintf(format, args...),
	})
}

func (g *gen) errorf(n any, context string, format string, args ...any) {
	g.fail(n, CodeUnrenderable, context, format, args...)
}

// classCondition returns the bool expression of a class:<name> attribute.
func (g *gen) classCondition(a *Attr) string {
	expr := strings.TrimSpace(a.Value)
	if strings.Contains(expr, "$") {
		g.fail(a, CodeSignal, "attribute "+strconv.Quote(a.Name), "a signal is only valid in a client expression")
		return ""
	}
	if g.isBoolType(a) {
		return expr
	}
	g.fail(a, CodeType, "attribute "+strconv.Quote(a.Name), "needs a bool expression")
	return ""
}

func (g *gen) add(builder, expr string) {
	g.write("%s.Add(%s)", builder, expr)
}

// lineAt emits a //line directive so that Go tooling and stack traces report
// .gx positions (REQ-TLS-02).
func (g *gen) lineAt(n Node) {
	at := posOf(n)
	if at.Line <= 0 {
		return
	}
	// A //line directive is only honored at column 1.
	g.b.WriteString(fmt.Sprintf("//line %s:%d:%d\n", filepath.Base(g.file.File), at.Line, at.Col))
}

// subtreeNeedsBlock reports whether ns holds a statement (a let or a control)
// anywhere below it.
func subtreeNeedsBlock(ns []Node) bool {
	for _, n := range ns {
		switch t := n.(type) {
		case *Let, *Control:
			return true
		case *Element:
			if subtreeNeedsBlock(t.Children) {
				return true
			}
		}
	}
	return false
}

// emitBody writes the statements of a function body and its return. A body
// with no statement below it is one template value.
func (g *gen) emitBody(ns []Node) {
	if !subtreeNeedsBlock(ns) {
		expr := g.childExprs(ns)
		if expr == "" {
			expr = "gx.Frag()"
		}
		for _, n := range ns {
			if _, comment := n.(*Comment); !comment {
				g.lineAt(n)
				break
			}
		}
		g.write("return %s", expr)
		return
	}
	g.write("var _b gx.Builder")
	g.emitStmts(ns, "_b")
	g.write("return _b.Node()")
}

// emitStmts writes a list of nodes as statements that add to a builder. The
// nodes between two statements are one template value (DR-11). A value is
// added where its nodes are in the source, so each expression runs in the
// order of the .gx file.
func (g *gen) emitStmts(ns []Node, builder string) {
	tb := newTmpl()
	var first Node
	flush := func() {
		if expr := g.tmplExpr(tb); expr != "" {
			g.lineAt(first)
			g.add(builder, expr)
		}
		tb, first = newTmpl(), nil
	}
	for _, n := range ns {
		switch t := n.(type) {
		case *Comment:
			// A {/* ... */} comment never renders (REQ-AUT-16).
		case *Let:
			flush()
			g.lineAt(t)
			g.write("%s := %s", t.Name, t.Expr)
		case *Control:
			flush()
			g.emitControl(t, builder)
		case *Element:
			pushed := g.keyAttrExpr(t)
			if pushed != "" {
				g.keyStack = append(g.keyStack, pushed)
			}
			if qual, name, ok := componentTag(t.Name); ok {
				if built := g.componentBlocks(t, qual, name, flush); built != nil {
					g.tmplValue(tb, g.componentCallExpr(t, qual, name, built), posOf(t))
				} else {
					g.tmplValue(tb, g.componentCallExpr(t, qual, name, nil), posOf(t))
				}
			} else if subtreeNeedsBlock(t.Children) {
				// The statements of the content run first, as the
				// source has them.
				flush()
				g.lineAt(t)
				nb := g.newBuilder()
				g.write("var %s gx.Builder", nb)
				g.emitStmts(t.Children, nb)
				g.tmplElement(tb, t, nb+".Node()", true)
			} else {
				g.tmplElement(tb, t, "", false)
			}
			if first == nil {
				first = t
			}
			if pushed != "" {
				g.keyStack = g.keyStack[:len(g.keyStack)-1]
			}
		default:
			if first == nil {
				first = n
			}
			g.tmplNodes(tb, []Node{n})
		}
	}
	flush()
}

func (g *gen) emitControl(c *Control, builder string) {
	g.lineAt(c)
	switch c.Kind {
	case "if":
		header := strings.TrimSpace(c.Header)
		if header == "" {
			header = "true"
		}
		// Each branch names the fragments of the other branch: the
		// render then knows the fragments that it does not have
		// (REQ-ACT-16).
		inBody, inElse := g.branchFragments(c.Body), g.branchFragments(c.Else)
		g.write("if %s {", header)
		g.ind++
		g.noFragments(builder, inElse, inBody)
		g.emitStmts(c.Body, builder)
		g.ind--
		if len(c.Else) > 0 || len(missing(inBody, inElse)) > 0 {
			g.write("} else {")
			g.ind++
			g.noFragments(builder, inBody, inElse)
			g.emitStmts(c.Else, builder)
			g.ind--
		}
		g.write("}")
	case "for":
		header := strings.TrimSpace(c.Header)
		if header == "" {
			g.write("for {")
		} else {
			g.write("for %s {", header)
		}
		g.ind++
		g.emitStmts(c.Body, builder)
		g.ind--
		g.write("}")
	case "switch":
		header := strings.TrimSpace(c.Header)
		if header == "" {
			g.write("switch {")
		} else {
			g.write("switch %s {", header)
		}
		g.ind++
		var all []fragmentRef
		own := make([][]fragmentRef, len(c.Cases))
		hasDefault := false
		for i, cs := range c.Cases {
			own[i] = g.branchFragments(cs.Body)
			all = append(all, missing(own[i], all)...)
			hasDefault = hasDefault || cs.IsDefault
		}
		for i, cs := range c.Cases {
			if cs.IsDefault {
				g.write("default:")
			} else {
				g.write("case %s:", cs.Header)
			}
			g.ind++
			g.noFragments(builder, all, own[i])
			g.emitStmts(cs.Body, builder)
			g.ind--
		}
		if !hasDefault && len(all) > 0 {
			g.write("default:")
			g.ind++
			g.noFragments(builder, all, nil)
			g.ind--
		}
		g.ind--
		g.write("}")
	}
}

// fragmentRef is one fragment of a branch: its name and the Go expression
// of its id.
type fragmentRef struct {
	name, id string
}

// missing returns the fragments of list that have is without.
func missing(list, have []fragmentRef) []fragmentRef {
	var out []fragmentRef
	for _, f := range list {
		found := false
		for _, h := range have {
			found = found || h.id == f.id
		}
		if !found {
			out = append(out, f)
		}
	}
	return out
}

// noFragments writes the mark of each fragment of other that the branch
// with the fragments own does not have.
func (g *gen) noFragments(builder string, other, own []fragmentRef) {
	for _, f := range missing(other, own) {
		g.add(builder, "gx.NoFragment("+f.id+")")
	}
}

// branchFragments returns the fragments of one branch of an if or a switch
// whose id has the same expression outside the branch: the fragment has no
// key of its own and no element with a key around it in the branch, and it
// is not in a loop, where each turn has its own id.
func (g *gen) branchFragments(ns []Node) []fragmentRef {
	var out []fragmentRef
	var walk func(ns []Node)
	walk = func(ns []Node) {
		for _, n := range ns {
			switch t := n.(type) {
			case *Control:
				if t.Kind == "for" {
					continue
				}
				walk(t.Body)
				walk(t.Else)
				for _, cs := range t.Cases {
					walk(cs.Body)
				}
			case *Element:
				if g.keyAttrExpr(t) != "" {
					continue
				}
				for i := range t.Attrs {
					if t.Attrs[i].Kind == AttrFragment {
						ref := fragmentRef{name: t.Attrs[i].Name, id: g.fragmentID(t, t.Attrs[i].Name)}
						if len(missing([]fragmentRef{ref}, out)) > 0 {
							out = append(out, ref)
						}
					}
				}
				walk(t.Children)
			}
		}
	}
	walk(ns)
	return out
}

// intTypes are the signed integer types of Go. A named type is not in the
// list: it can have a String method.
var intTypes = map[string]bool{"int": true, "int8": true, "int16": true, "int32": true, "int64": true}

// exprValue returns the gx.Node expression for a text expression.
func (g *gen) exprValue(n any, raw string) string {
	expr := strings.TrimSpace(raw)
	if expr == "" || strings.Contains(expr, "$") {
		if strings.Contains(expr, "$") {
			g.errorf(n, "expression "+strconv.Quote(expr), "a signal is only valid in a client expression")
		}
		return "gx.Text(\"\")"
	}
	if lit, ok := g.res.codeFiles[n]; ok {
		return lit
	}
	t := g.res.types[n]
	switch {
	case t == nil:
		g.errorf(n, "expression "+strconv.Quote(expr), "cannot determine the type")
		return "gx.Text(\"\")"
	case t.String() == "string":
		return "gx.Text(" + expr + ")"
	case g.res.isNode(t):
		return expr
	case t.String() == "github.com/alternayte/gx.SafeHTML":
		return "gx.Raw(" + expr + ")"
	case isSecretType(t):
		// A conversion gives the secret in clear. String gives the
		// redacted form (SI-04).
		return "gx.Text((" + expr + ").String())"
	case isNamedUnderlying(t, types.String):
		return "gx.Text(string(" + expr + "))"
	case intTypes[t.String()]:
		// The render writes the digits with no string (NFR-03).
		return "gx.Int(int64(" + expr + "))"
	case g.res.renderable(t):
		return "gx.Value(" + expr + ")"
	default:
		g.errorf(n, "expression "+strconv.Quote(expr), "cannot render a value of type %s", t.String())
		return "gx.Text(\"\")"
	}
}

func (g *gen) elementExpr(el *Element) string {
	if el.HasRaw {
		// The contents of script and style are raw (REQ-AUT-03). They are
		// a constant of the template, so the conversion is safe.
		if el.RawText == "" {
			return g.elementCall(el, "")
		}
		return g.elementCall(el, "gx.Raw(gx.SafeHTML("+strconv.Quote(el.RawText)+"))")
	}
	return g.elementCall(el, g.childExprs(el.Children))
}

func (g *gen) elementCall(el *Element, childrenExpr string) string {
	attrs := g.attrsExpr(el)
	if childrenExpr == "" {
		return fmt.Sprintf("gx.El(%s, %s)", strconv.Quote(el.Name), attrs)
	}
	return fmt.Sprintf("gx.El(%s, %s, %s)", strconv.Quote(el.Name), attrs, childrenExpr)
}

// childExprs returns a list of nodes with no statement below it as one
// gx.Node expression: a template value, or "" for no content.
func (g *gen) childExprs(ns []Node) string {
	tb := newTmpl()
	g.tmplNodes(tb, ns)
	return g.tmplExpr(tb)
}

func (g *gen) attrsExpr(el *Element) string {
	var parts []string
	var static []string
	var classParts []string
	var styleParts []string
	// topics counts the on:topic directives of the element.
	topics := 0
	if el == g.rootEl && len(g.file.Signals) > 0 {
		static = append(static, g.signalsAttrs()...)
		static = append(static, g.sharedAttrs()...)
	}
	spread := false
	flush := func() {
		if len(static) == 0 {
			return
		}
		parts = append(parts, "gx.Attrs{"+strings.Join(static, ", ")+"}")
		static = nil
	}
	activeMode := ""
	for i := range el.Attrs {
		if el.Attrs[i].Kind == AttrString && el.Attrs[i].Name == "active" {
			activeMode = el.Attrs[i].Value
			break
		}
	}
	for i := range el.Attrs {
		a := &el.Attrs[i]
		if a.Kind == AttrString && a.Name == "active" {
			continue // a gx directive, not an HTML attribute
		}
		// The class attribute and the class:<name> directives join in
		// source order (REQ-AUT-10).
		switch a.Kind {
		case AttrString:
			if a.Name == "class" {
				classParts = append(classParts, strconv.Quote(a.Value))
				continue
			}
			if a.Name == "style" {
				styleParts = append(styleParts, "gx.Style("+strconv.Quote(a.Value)+")")
				continue
			}
		case AttrBool:
			if rest, ok := strings.CutPrefix(a.Name, "class:"); ok {
				classParts = append(classParts, strconv.Quote(rest))
				continue
			}
		case AttrExpr:
			if rest, ok := strings.CutPrefix(a.Name, "class:"); ok {
				if strings.Contains(a.Value, "$") {
					if site := g.res.clientBy[a]; site != nil {
						if v, ok := g.clientAttrValue(a, site); ok {
							if tree, ok := g.clientAttrTree(a, site); ok {
								static = append(static, fmt.Sprintf("gx.Client(%s, %s, %s)", strconv.Quote("data-class:"+rest), v, tree))
							}
						}
					}
					continue
				}
				if cond := g.classCondition(a); cond != "" {
					classParts = append(classParts, fmt.Sprintf("gx.When(%s, %s)", strconv.Quote(rest), cond))
				}
				continue
			}
			if a.Name == "class" {
				if v, ok := g.attrValueExpr(a, a.Value); ok {
					classParts = append(classParts, v)
				}
				continue
			}
		}
		switch a.Kind {
		case AttrSpread:
			spread = true
			flush()
			parts = append(parts, strings.TrimSpace(a.Value))
		case AttrString:
			kind := "gx.AttrText"
			if isURLAttr(a.Name) {
				kind = "gx.AttrURL"
			}
			static = append(static, fmt.Sprintf("gx.Attr{Key: %s, Value: %s, Kind: %s}",
				strconv.Quote(a.Name), strconv.Quote(a.Value), kind))
		case AttrBool:
			static = append(static, fmt.Sprintf("gx.Bool(%s, true)", strconv.Quote(a.Name)))
		case AttrModule:
			// The render names the file of the module. The value is not
			// a string that user data can equal (SI-01).
			static = append(static, "gx.ElementModule("+strconv.Quote(a.Value)+")")
		case AttrExpr:
			target := a.Name
			if rest, ok := strings.CutPrefix(target, "attr:"); ok {
				target = rest
			}
			value := strings.TrimSpace(a.Value)
			if (isBoolAttr(target) || el.boolAttrs[target]) && g.isBoolType(a) && !strings.Contains(value, "$") {
				static = append(static, fmt.Sprintf("gx.Bool(%s, %s)", strconv.Quote(target), value))
				continue
			}
			if isURLAttr(a.Name) {
				t := g.res.types[a]
				value := ""
				switch {
				case t != nil && t.String() == "github.com/alternayte/gx.URL":
					value = "string(" + strings.TrimSpace(a.Value) + ")"
				case g.res.isURLValue(t):
					value = strings.TrimSpace(a.Value) + ".URL()"
				}
				if value != "" {
					active := `"page"`
					if activeMode == "section" {
						active = `"section"`
					}
					static = append(static, fmt.Sprintf("gx.Attr{Key: %s, Value: %s, Kind: gx.AttrURL, Active: %s}",
						strconv.Quote(a.Name), value, active))
				}
				continue
			}
			if a.Name == "key" {
				if v, ok := g.attrValueExpr(a, a.Value); ok {
					static = append(static, fmt.Sprintf("gx.Attr{Key: \"data-gx-key\", Value: %s, Kind: gx.AttrText}", v))
				}
				continue
			}
			if a.Name == "style" {
				if g.isStyleType(a) {
					styleParts = append(styleParts, "gx.Style("+strings.TrimSpace(a.Value)+")")
				}
				continue
			}
			if a.Name == "transition" {
				if !strings.Contains(a.Value, "$") {
					styleParts = append(styleParts, "gx.TransitionStyle("+strings.TrimSpace(a.Value)+")")
				}
				continue
			}
			if site := g.res.clientBy[a]; site != nil {
				// An element that invokes a tool names the tool, so the
				// runtime registers it while the element is on the page
				// (REQ-AI-06).
				for _, mark := range g.toolMarks(a, site) {
					if !slices.Contains(static, mark) {
						static = append(static, mark)
					}
				}
				v, ok, isAction := g.actionAttr(a, site)
				if arg, isTopic := topicArg(a.Name); isTopic {
					// on:topic runs an action with the session of the
					// viewer; the element carries the token of its topic
					// (REQ-ACT-22).
					switch {
					case !isAction:
						g.fail(a, CodeTopic, "on:topic", "the handler is not an action: write on:topic(p.Orders)={route.Fresh{...}}")
					case topics > 0:
						g.fail(a, CodeTopic, "on:topic", "an element listens to one topic: put the second on:topic on a child element")
					case ok && arg != "":
						topics++
						static = append(static, v, fmt.Sprintf("gx.Attr{Key: %s, Value: gx.TopicToken(%s), Kind: gx.AttrText}", strconv.Quote("data-gx-topic"), arg))
					}
					continue
				}
				if isAction {
					if ok {
						if hasOptimistic(el, a) {
							// The action of an optimistic update does
							// not run a second time: the runtime puts
							// the signals back at the first failure
							// (REQ-ACT-18).
							v = strings.Replace(v, "gx.On("+strconv.Quote(strings.TrimPrefix(a.Name, "on:")), "gx.On("+strconv.Quote(strings.TrimPrefix(a.Name, "on:")+".optimistic"), 1)
						}
						static = append(static, v)
					}
					continue
				}
				name, ok := g.clientAttrName(a)
				if !ok {
					continue
				}
				if v, ok := g.clientAttrValue(a, site); ok {
					if strings.HasPrefix(a.Name, "bind:") {
						// The value is the name of a signal, in each
						// form of the attribute.
						static = append(static, fmt.Sprintf("gx.Attr{Key: %s, Value: %s, Kind: gx.AttrText}",
							strconv.Quote(name), v))
					} else if tree, ok := g.clientAttrTree(a, site); ok {
						if a.Optimistic {
							keep, wrote := g.keepExpr(site)
							form := g.optimisticForm(el, a)
							switch {
							case g.optimisticAction(el, a) == nil && !form:
								g.fail(a, CodeOptimistic, "optimistic directive", "the element has no on:%s handler that invokes an action", onEvent(a.Name))
								continue
							case !wrote:
								g.fail(a, CodeOptimistic, "optimistic directive", "the statements write no signal of this component")
								continue
							}
							// The runtime saves each signal that the
							// statements write, and the widget script
							// saves the signals of the widget.
							v = keep + " + " + v
							tree = "gx.ExprOp(" + strconv.Quote("keep") + ", " + tree + ")"
							if form {
								// A Gx form submits from the capture
								// listener of the runtime, before the
								// listeners of the form. The runtime
								// dispatches gx-submit on the form just
								// before it sends the request (REQ-ACT-18).
								name = "data-on:gx-submit"
							}
						}
						static = append(static, fmt.Sprintf("gx.Client(%s, %s, %s)", strconv.Quote(name), v, tree))
					}
				}
				continue
			}
			if isDirective(a.Name) {
				continue
			}
			value, ok := g.attrValueExpr(a, a.Value)
			if !ok {
				continue
			}
			static = append(static, fmt.Sprintf("gx.Attr{Key: %s, Value: %s, Kind: gx.AttrText}",
				strconv.Quote(a.Name), value))
		}
	}
	if len(styleParts) > 0 {
		styleAttr := fmt.Sprintf("gx.Attr{Key: \"style\", Value: string(gx.StyleJoin(%s)), Kind: gx.AttrStyle}", strings.Join(styleParts, ", "))
		if spread {
			parts = append([]string{"gx.Attrs{" + styleAttr + "}"}, parts...)
		} else {
			static = append([]string{styleAttr}, static...)
		}
	}
	if len(classParts) > 0 {
		classAttr := fmt.Sprintf("gx.Attr{Key: \"class\", Value: %s, Kind: gx.AttrText}", classExpr(classParts))
		if spread {
			parts = append([]string{"gx.Attrs{" + classAttr + "}"}, parts...)
		} else {
			static = append([]string{classAttr}, static...)
		}
	}
	for i := range el.Attrs {
		if el.Attrs[i].Kind != AttrFragment {
			continue
		}
		idAttr := fmt.Sprintf("gx.Attr{Key: \"id\", Value: %s, Kind: gx.AttrText}", g.fragmentID(el, el.Attrs[i].Name))
		if spread {
			// The id comes first and again after the spread: the last
			// attribute of a name wins at the position of the first, and
			// a patch finds the fragment by this id.
			flush()
			parts = append([]string{"gx.Attrs{" + idAttr + "}"}, parts...)
			parts = append(parts, "gx.Attrs{"+idAttr+"}")
		} else {
			static = append([]string{idAttr}, static...)
		}
		break
	}
	flush()
	switch len(parts) {
	case 0:
		return "nil"
	case 1:
		return parts[0]
	default:
		return "gx.JoinAttrs(" + strings.Join(parts, ", ") + ")"
	}
}

// fragmentFunc generates the function of one #fragment element.
func (g *gen) fragmentFunc(el *Element) {
	var frag *Attr
	for i := range el.Attrs {
		if el.Attrs[i].Kind == AttrFragment {
			frag = &el.Attrs[i]
			break
		}
	}
	if frag == nil {
		return
	}
	name := g.name + upperFirst(frag.Name)
	g.lineAt(el)
	var params []string
	keyParam := ""
	if g.scoped && !declaresKey(fragmentParams(el)) {
		// A fragment in a signal-bearing component takes the instance
		// key first (REQ-ACT-14).
		params = append(params, "key gx.Key")
		keyParam = "key"
	} else if declaresKey(fragmentParams(el)) {
		keyParam = "gx.Key(key)"
	}
	if usesP(el) {
		params = append(params, "p "+g.name+"Props")
	}
	if ps := strings.TrimSpace(frag.Value); ps != "" {
		params = append(params, ps)
	}
	g.write("func %s(%s) gx.Node {", name, strings.Join(params, ", "))
	g.ind++
	var args []string
	for _, param := range splitParams(strings.Join(params, ", ")) {
		args = append(args, firstIdent(param))
	}
	g.devHook(name, args)
	savedFrag, savedKey := g.inFragment, g.fragKey
	g.inFragment, g.fragKey = true, keyParam
	g.emitBody([]Node{el})
	g.inFragment, g.fragKey = savedFrag, savedKey
	g.ind--
	g.write("}")
}

// devHook writes the first lines of a generated function: in a dev build,
// a swap can replace the function with interpreted code (REQ-DEV-02).
// gx.Dev is a constant that is false in a production build, so the
// compiler removes the lines there.
func (g *gen) devHook(name string, args []string) {
	for _, arg := range args {
		if arg == "" || arg == "_" {
			return // a parameter with no name cannot be passed on
		}
	}
	pkgPath := ""
	if g.pkg.Module != nil {
		pkgPath = modulePathOf(g.pkg.Module, g.pkg.Dir)
	}
	g.write("if gx.Dev {")
	g.ind++
	g.write("if _n, _ok := gx.DevRender(%s, %s, %s); _ok {", strconv.Quote(pkgPath), strconv.Quote(name), strings.Join(args, ", "))
	g.ind++
	g.write("return _n")
	g.ind--
	g.write("}")
	g.ind--
	g.write("}")
}

// usesP reports whether the subtree reads the props value p.
func usesP(el *Element) bool {
	found := false
	visitExprs([]Node{el}, func(expr string) {
		if hasIdent(expr, "p") {
			found = true
		}
	})
	return found
}

// visitExprs calls fn for every expression text in ns.
func visitExprs(ns []Node, fn func(string)) {
	for _, n := range ns {
		switch t := n.(type) {
		case *Expr:
			fn(t.Data)
		case *Let:
			fn(t.Expr)
		case *Control:
			fn(t.Header)
			visitExprs(t.Body, fn)
			visitExprs(t.Else, fn)
			for _, c := range t.Cases {
				fn(c.Header)
				visitExprs(c.Body, fn)
			}
		case *Element:
			for i := range t.Attrs {
				if t.Attrs[i].Kind == AttrExpr || t.Attrs[i].Kind == AttrSpread {
					fn(t.Attrs[i].Value)
				}
			}
			visitExprs(t.Children, fn)
		}
	}
}

// hasIdent reports whether s holds ident as a whole identifier.
func hasIdent(s, ident string) bool {
	for i := 0; i+len(ident) <= len(s); i++ {
		if s[i:i+len(ident)] != ident {
			continue
		}
		before := i == 0 || !isIdentByte(s[i-1])
		after := i+len(ident) == len(s) || !isIdentByte(s[i+len(ident)])
		if before && after {
			return true
		}
	}
	return false
}

func isIdentByte(c byte) bool {
	return c == '_' || isLetter(c) || isDigit(c)
}

// classExpr returns the Go expression of a class value.
func classExpr(parts []string) string {
	if len(parts) == 1 {
		return parts[0]
	}
	return "gx.Classes(" + strings.Join(parts, ", ") + ")"
}

func (g *gen) attrValueExpr(n any, raw string) (string, bool) {
	expr := strings.TrimSpace(raw)
	if strings.Contains(expr, "$") {
		g.errorf(n, "attribute "+strconv.Quote(expr), "a signal is only valid in a client expression")
		return "", false
	}
	t := g.res.types[n]
	switch {
	case t == nil:
		g.errorf(n, "attribute "+strconv.Quote(expr), "cannot determine the type")
		return "", false
	case t.String() == "string":
		return expr, true
	case isSecretType(t):
		return "(" + expr + ").String()", true
	case isNamedUnderlying(t, types.String):
		return "string(" + expr + ")", true
	case g.res.renderable(t):
		return "gx.TextValue(" + expr + ")", true
	default:
		g.errorf(n, "attribute "+strconv.Quote(expr), "cannot render a value of type %s", t.String())
		return "", false
	}
}

// childPart is the default slot ("children") or one named slot of a component
// call.
type childPart struct {
	key   string
	slot  *Element
	nodes []Node
}

func splitChildren(ns []Node) []childPart {
	var parts []childPart
	index := map[string]int{}
	add := func(key string, nodes []Node, slot *Element, exists bool) {
		if i, ok := index[key]; ok {
			parts[i].nodes = append(parts[i].nodes, nodes...)
			return
		}
		if !exists {
			return
		}
		index[key] = len(parts)
		parts = append(parts, childPart{key: key, slot: slot, nodes: nodes})
	}
	for _, n := range ns {
		if el, ok := n.(*Element); ok && strings.HasPrefix(el.Name, ":") {
			add(strings.TrimPrefix(el.Name, ":"), el.Children, el, true)
			continue
		}
		if t, ok := n.(*Text); ok && strings.TrimSpace(t.Data) == "" {
			continue
		}
		add("children", []Node{n}, nil, true)
	}
	return parts
}

// componentBlocks writes the builders of the parts of a component call that
// hold statements, and returns the expression of each part. It calls flush
// before the first statement. It returns nil for a call with no such part.
func (g *gen) componentBlocks(el *Element, qual, name string, flush func()) map[string]string {
	comp, _, _ := g.resolveComponent(qual, name)
	var built map[string]string
	for _, part := range splitChildren(el.Children) {
		if comp != nil && g.isSlotProp(comp, part) {
			continue // the slot closure carries the statements
		}
		if subtreeNeedsBlock(part.nodes) {
			if built == nil {
				flush()
				g.lineAt(el)
				built = map[string]string{}
			}
			nb := g.newBuilder()
			g.write("var %s gx.Builder", nb)
			g.emitStmts(part.nodes, nb)
			built[part.key] = nb + ".Node()"
		}
	}
	return built
}

// isSlotProp reports whether the part fills a gx.Slot[T] prop.
func (g *gen) isSlotProp(comp *Component, part childPart) bool {
	propName := "Children"
	if part.key != "children" {
		propName = upperFirst(part.key)
	}
	prop, ok := findProp(comp, lowerFirst(propName))
	if !ok {
		return false
	}
	_, isSlot := slotTypeArg(prop.Type)
	return isSlot
}

// slotClosure returns a func(value T) gx.Node for a gx.Slot[T] prop.
func (g *gen) slotClosure(param, elemType string, ns []Node) string {
	sub := &gen{l: g.l, res: g.res, pkg: g.pkg, file: g.file, name: g.name, ind: 1, tmpls: g.tmpls}
	sub.emitBody(ns)
	return "func(" + param + " " + elemType + ") gx.Node {\n" + sub.b.String() + "}"
}

// componentCallExpr returns the Go call expression for a component element.
func (g *gen) componentCallExpr(el *Element, qual, name string, built map[string]string) string {
	comp, targetPkg, alias := g.resolveComponent(qual, name)
	if comp == nil {
		return "nil"
	}
	valueFor := map[string]string{}
	// islandOption is the load option of an island tag, as a call argument.
	islandOption := ""
	for i := range el.Attrs {
		a := &el.Attrs[i]
		if a.Kind == AttrFragment || a.Kind == AttrSpread || isDirective(a.Name) {
			continue
		}
		if comp.Island != nil && a.Name == islandLoadAttr {
			if strategy, media, why := islandLoad(a); why == "" {
				if strategy == "media" {
					islandOption += ", gx.IslandMedia(" + strconv.Quote(media) + ")"
				} else {
					islandOption += ", gx.IslandLoad(" + strconv.Quote(strategy) + ")"
				}
			}
			continue
		}
		prop, ok := findProp(comp, a.Name)
		if !ok {
			continue
		}
		switch a.Kind {
		case AttrString:
			valueFor[prop.Name] = strconv.Quote(a.Value)
		case AttrBool:
			valueFor[prop.Name] = "true"
		case AttrExpr:
			if elem, isRef := signalRefArg(prop.Type); isRef {
				if v, ok := g.signalRefValue(a, elem); ok {
					valueFor[prop.Name] = v
				}
				continue
			}
			if lit, ok := g.res.codeFiles[a]; ok {
				valueFor[prop.Name] = lit
				continue
			}
			valueFor[prop.Name] = strings.TrimSpace(a.Value)
		}
	}
	for _, part := range splitChildren(el.Children) {
		propName := "Children"
		if part.key != "children" {
			propName = upperFirst(part.key)
		}
		prop, ok := findProp(comp, lowerFirst(propName))
		if !ok {
			continue
		}
		if elem, isSlot := slotTypeArg(prop.Type); isSlot {
			valueFor[prop.Name] = g.slotClosure(slotLetName(part.slot), elem, part.nodes)
			continue
		}
		expr, ok := built[part.key]
		if !ok {
			expr = g.childExprs(part.nodes)
		}
		if expr == "" {
			continue
		}
		valueFor[prop.Name] = expr
	}

	if g.res.componentScoped(g.l, targetPkg, comp.File, comp, map[*File]bool{}) {
		if key := g.callKeyExpr(el); key != "" {
			valueFor["GxKey"] = key
		}
	}

	if comp.Island != nil {
		// The key of an island tag is the id of its element, so a morph
		// pairs the island with its own row (REQ-ISL-06).
		if key := g.keyAttrValue(el); key != "" {
			islandOption = ", gx.IslandKey(gx.InstanceKey(" + key + "))" + islandOption
		}
	}

	cross := targetPkg != g.pkg
	var fields []string
	for idx, prop := range comp.Props {
		if v, ok := valueFor[prop.Name]; ok {
			fields = append(fields, prop.Name+": "+v)
			continue
		}
		if !prop.HasDefault {
			continue // the checker reports the missing prop
		}
		if comp.Island != nil {
			continue // a field of the props struct keeps its zero value
		}
		def := prop.Default
		if cross && comp.File != nil {
			if names := g.res.quals[comp.File][idx]; len(names) > 0 {
				def = qualifyDefault(def, names, alias)
			}
			for qual, path := range g.res.qualPkgs[comp.File][idx] {
				if g.extra == nil {
					g.extra = map[string]string{}
				}
				g.extra[qual] = path
			}
		}
		fields = append(fields, prop.Name+": "+def)
	}
	if v, ok := valueFor["GxKey"]; ok && !hasProp(comp.File, "GxKey") {
		fields = append(fields, "GxKey: "+v)
	}
	sel := ""
	if alias != "" {
		sel = alias + "."
	}
	props := sel + comp.Name + "Props{" + strings.Join(fields, ", ") + "}"
	return sel + comp.Name + "(" + props + islandOption + ")"
}

// extraImportsMark holds the place of the imports that a call site adds
// after the import block is written.
const extraImportsMark = "//gx:extra-imports"

// withExtraImports returns the generated source with the imports of the
// prop defaults of other packages. An import the file already has is not
// added twice.
func (g *gen) withExtraImports() []byte {
	have := map[string]bool{"github.com/alternayte/gx": true}
	for _, im := range g.file.Imports {
		have[importPath(im.Raw)] = true
	}
	quals := make([]string, 0, len(g.extra))
	for qual, path := range g.extra {
		if !have[path] {
			quals = append(quals, qual)
		}
	}
	sort.Strings(quals)
	var lines []string
	for _, qual := range quals {
		lines = append(lines, qual+" "+strconv.Quote(g.extra[qual]))
	}
	return bytes.Replace(g.b.Bytes(), []byte(extraImportsMark), []byte(strings.Join(lines, "\n")), 1)
}

func (g *gen) resolveComponent(qual, name string) (*Component, *Package, string) {
	return resolveComponent(g.l, g.pkg, g.file, qual, name)
}

// qualifyDefault rewrites package-owned identifiers of a default expression to
// the qualifier used at the call site.
func qualifyDefault(src string, names map[string]bool, alias string) string {
	expr, err := goparser.ParseExpr(src)
	if err != nil {
		return src
	}
	rewriteQualified(expr, names, alias)
	var b bytes.Buffer
	goprinter.Fprint(&b, token.NewFileSet(), expr)
	return b.String()
}

func rewriteQualified(expr ast.Expr, names map[string]bool, alias string) {
	switch e := expr.(type) {
	case *ast.Ident:
		if names[e.Name] {
			e.Name = alias + "." + e.Name
		}
	case *ast.SelectorExpr:
		rewriteQualified(e.X, names, alias)
	case *ast.ParenExpr:
		rewriteQualified(e.X, names, alias)
	case *ast.StarExpr:
		rewriteQualified(e.X, names, alias)
	case *ast.UnaryExpr:
		rewriteQualified(e.X, names, alias)
	case *ast.BinaryExpr:
		rewriteQualified(e.X, names, alias)
		rewriteQualified(e.Y, names, alias)
	case *ast.CallExpr:
		rewriteQualified(e.Fun, names, alias)
		for _, a := range e.Args {
			rewriteQualified(a, names, alias)
		}
	case *ast.IndexExpr:
		rewriteQualified(e.X, names, alias)
		rewriteQualified(e.Index, names, alias)
	case *ast.IndexListExpr:
		rewriteQualified(e.X, names, alias)
		for _, i := range e.Indices {
			rewriteQualified(i, names, alias)
		}
	case *ast.CompositeLit:
		if e.Type != nil {
			rewriteQualified(e.Type, names, alias)
		}
		for _, elt := range e.Elts {
			if kv, ok := elt.(*ast.KeyValueExpr); ok {
				rewriteQualified(kv.Value, names, alias)
				continue
			}
			if v, ok := elt.(ast.Expr); ok {
				rewriteQualified(v, names, alias)
			}
		}
	case *ast.ArrayType:
		if e.Elt != nil {
			rewriteQualified(e.Elt, names, alias)
		}
	case *ast.MapType:
		rewriteQualified(e.Key, names, alias)
		rewriteQualified(e.Value, names, alias)
	case *ast.TypeAssertExpr:
		rewriteQualified(e.X, names, alias)
	case *ast.SliceExpr:
		rewriteQualified(e.X, names, alias)
	}
}

func isNamedUnderlying(t types.Type, kind types.BasicKind) bool {
	if _, ok := t.(*types.Named); !ok {
		return false
	}
	b, ok := t.Underlying().(*types.Basic)
	return ok && b.Kind() == kind
}

func (g *gen) isBoolType(n any) bool {
	t := g.res.types[n]
	return t != nil && t.String() == "bool"
}

func (g *gen) isStyleType(n any) bool {
	t := g.res.types[n]
	return t != nil && t.String() == "github.com/alternayte/gx.Style"
}

// clientAttrName returns the adapter attribute name of a client directive
// (REQ-ACT-08).
func (g *gen) clientAttrName(a *Attr) (string, bool) {
	name, err := adapterAttrName(a.Name)
	if err != nil {
		g.fail(a, CodeEventMod, "event modifier", "%s", err)
		return "", false
	}
	return name, true
}

// toolMarks returns the attributes that name each tool that an on: handler
// invokes: data-gx-tool with the name of the tool, and data-gx-tool-scope
// with the signal scope of the component instance (REQ-AI-06).
func (g *gen) toolMarks(a *Attr, site *clientSite) []string {
	if !strings.HasPrefix(a.Name, "on:") || site.node == nil {
		return nil
	}
	var out []string
	ast.Inspect(site.node, func(n ast.Node) bool {
		expr, ok := n.(ast.Expr)
		if !ok {
			return true
		}
		def := g.res.routeDefs[namedTypeKey(g.res.exprTypes[expr])]
		if def == nil || def.tool == nil || !def.tool.tool {
			return true
		}
		out = append(out, fmt.Sprintf("gx.Attr{Key: %s, Value: %s, Kind: gx.AttrText}", strconv.Quote("data-gx-tool"), strconv.Quote(toolName(def))))
		if g.scoped {
			out = append(out, fmt.Sprintf("gx.Attr{Key: %s, Value: gx.ScopeString(%s, %s), Kind: gx.AttrText}",
				strconv.Quote("data-gx-tool-scope"), strconv.Quote(g.file.Package+"."+g.name), g.keyExpr()))
		}
		return false
	})
	return out
}

// actionAttr returns the gx.On call of an on: handler that is one route
// literal. isAction is false for every other client expression.
func (g *gen) actionAttr(a *Attr, site *clientSite) (v string, ok, isAction bool) {
	spec, isOn := strings.CutPrefix(a.Name, "on:")
	if !isOn || site.block {
		return "", false, false
	}
	expr, isExpr := site.node.(ast.Expr)
	if !isExpr {
		return "", false, false
	}
	key := namedTypeKey(g.res.exprTypes[expr])
	if key == "" || !g.res.routeKeys[key] {
		return "", false, false
	}
	if _, good := g.clientAttrName(a); !good {
		return "", false, true
	}
	if _, isTopic := topicArg(a.Name); isTopic {
		// The argument is a server value: the element carries its token,
		// and the event is the event of every topic (REQ-ACT-22).
		spec = onevent.Topic
	}
	t := &transpiler{
		res:       g.res,
		file:      g.file,
		scopeBase: g.file.Package + "." + g.name,
		keyExpr:   g.keyExpr(),
		scoped:    g.scoped,
	}
	v, err := t.actionAttr(spec, expr, key)
	if err != nil {
		g.fail(a, CodeClientType, "client expression", "%s", err)
		return "", false, true
	}
	return v, true, true
}

// clientAttrValue returns the Go expression of the adapter attribute of one
// client expression (REQ-ACT-07).
func (g *gen) clientAttrValue(a *Attr, site *clientSite) (string, bool) {
	t := &transpiler{
		res:       g.res,
		file:      g.file,
		scopeBase: g.file.Package + "." + g.name,
		keyExpr:   g.keyExpr(),
		scoped:    g.scoped,
	}
	if site.block {
		block, ok := site.node.(*ast.BlockStmt)
		if !ok {
			return "", false
		}
		v, err := t.transpileStatements(block)
		if err != nil {
			g.fail(a, CodeClientType, "client expression", "%s", err)
			return "", false
		}
		return v, true
	}
	expr, ok := site.node.(ast.Expr)
	if !ok {
		return "", false
	}
	if strings.HasPrefix(a.Name, "bind:") {
		// data-bind takes the dotted signal name, not an expression.
		id, ok := expr.(*ast.Ident)
		if !ok {
			return "", false
		}
		name, ok := strings.CutPrefix(id.Name, "_gxSig_")
		if !ok {
			return "", false
		}
		return "gx.SignalName(" + strconv.Quote(g.file.Package+"."+g.name) + ", " + g.keyExpr() + ", " + strconv.Quote(lowerFirst(name)) + ")", true
	}
	if key := namedTypeKey(g.res.exprTypes[expr]); key != "" && g.res.routeKeys[key] {
		v, err := t.actionValue(expr, key)
		if err != nil {
			g.fail(a, CodeClientType, "client expression", "%s", err)
			return "", false
		}
		return v, true
	}
	v, err := t.transpileValue(expr)
	if err != nil {
		g.fail(a, CodeClientType, "client expression", "%s", err)
		return "", false
	}
	return v, true
}

// clientAttrTree returns the Go expression of one client expression as
// data, for a widget (SI-15). It reads the expression that clientAttrValue
// reads.
func (g *gen) clientAttrTree(a *Attr, site *clientSite) (string, bool) {
	t := &transpiler{
		res:       g.res,
		file:      g.file,
		scopeBase: g.file.Package + "." + g.name,
		keyExpr:   g.keyExpr(),
		scoped:    g.scoped,
	}
	fail := func(err error) (string, bool) {
		g.fail(a, CodeClientType, "client expression", "%s", err)
		return "", false
	}
	if site.block {
		block, ok := site.node.(*ast.BlockStmt)
		if !ok {
			return "", false
		}
		v, err := t.treeStatements(block)
		if err != nil {
			return fail(err)
		}
		return v, true
	}
	expr, ok := site.node.(ast.Expr)
	if !ok {
		return "", false
	}
	if key := namedTypeKey(g.res.exprTypes[expr]); key != "" && g.res.routeKeys[key] {
		v, err := t.treeCall(expr, key)
		if err != nil {
			return fail(err)
		}
		return "gx.ExprOp(" + strconv.Quote("do") + ", " + v + ")", true
	}
	v, err := t.treeValue(expr)
	if err != nil {
		return fail(err)
	}
	return v, true
}

// keyExpr returns the instance key of the component or fragment that is
// being generated, as a Go expression (REQ-ACT-06).
func (g *gen) keyExpr() string {
	if g.inFragment && g.fragKey != "" {
		return g.fragKey
	}
	if g.scoped {
		return "p.GxKey"
	}
	return ""
}

// parentKeyExpr returns the instance key of the enclosing call site.
func (g *gen) parentKeyExpr() string {
	if n := len(g.keyStack); n > 0 {
		return g.keyStack[n-1]
	}
	if g.inFragment && g.fragKey != "" {
		return g.fragKey
	}
	if g.scoped {
		return "p.GxKey"
	}
	return ""
}

// keyAttrExpr returns the Go expression of a key={expr} attribute, or "".
func (g *gen) keyAttrExpr(el *Element) string {
	for i := range el.Attrs {
		a := &el.Attrs[i]
		if a.Kind == AttrExpr && a.Name == "key" {
			return "gx.InstanceKey(" + strings.TrimSpace(a.Value) + ")"
		}
	}
	return ""
}

// keyAttrValue returns the key expression of an element as Go source, or
// "". A static key string becomes a quoted literal.
func (g *gen) keyAttrValue(el *Element) string {
	for i := range el.Attrs {
		a := &el.Attrs[i]
		if a.Name != "key" {
			continue
		}
		if a.Kind == AttrExpr {
			return strings.TrimSpace(a.Value)
		}
		if a.Kind == AttrString {
			return strconv.Quote(a.Value)
		}
	}
	return ""
}

// signalRefValue returns the Go expression of a gx.SignalRef prop value
// (REQ-ACT-07). The caller names its own signal or passes a parent ref on.
func (g *gen) signalRefValue(a *Attr, elem string) (string, bool) {
	src := strings.TrimSpace(a.Value)
	if name, ok := strings.CutPrefix(src, "$"); ok && isIdent(name) {
		return "gx.Ref[" + elem + "](gx.SignalRefPath(" + strconv.Quote(g.file.Package+"."+g.name) + ", " + g.keyExpr() + ", " + strconv.Quote(lowerFirst(name)) + "))", true
	}
	if name, ok := strings.CutPrefix(src, "p."); ok && isIdent(name) {
		return "gx.Ref[" + elem + "](string(p." + name + "))", true
	}
	g.fail(a, CodeClientType, "signal ref", "a signal ref prop takes $Signal or a parent signal ref")
	return "", false
}

// isIdent reports whether s is a Go identifier.
func isIdent(s string) bool {
	if s == "" || !isLetter(s[0]) && s[0] != '_' {
		return false
	}
	for i := 1; i < len(s); i++ {
		if !isIdentByte(s[i]) {
			return false
		}
	}
	return true
}

// callKeyExpr returns the instance key a scoped component call passes
// (REQ-ACT-06).
func (g *gen) callKeyExpr(el *Element) string {
	if own := g.keyAttrValue(el); own != "" {
		return "gx.InstanceKey(" + own + ")"
	}
	site := g.callSite(el)
	if parent := g.parentKeyExpr(); parent != "" {
		return fmt.Sprintf("gx.ChildKey(%s, %d)", parent, site)
	}
	return fmt.Sprintf("gx.ChildKey(\"\", %d)", site)
}

// callSite returns the number of a component call in its file: the place of
// the tag among the component tags of the file, from 1. The number does
// not hold a line or a column, so an edit of the markup around the tag
// keeps the signal namespace of the instance (REQ-DEV-02).
func (g *gen) callSite(el *Element) int {
	if g.sites == nil {
		g.sites = map[*Element]int{}
		walkElements(g.file.Body, func(e *Element) {
			if _, _, ok := componentTag(e.Name); ok || e.elementTag != "" {
				g.sites[e] = len(g.sites) + 1
			}
		})
	}
	if n, ok := g.sites[el]; ok {
		return n
	}
	// An element that the walk did not reach keeps a number of its own.
	g.sites[el] = len(g.sites) + 1
	return g.sites[el]
}

// fragmentID returns the Go expression of the id of one fragment instance
// (REQ-AUT-13).
func (g *gen) fragmentID(el *Element, name string) string {
	prefix := strconv.Quote(lowerFirst(g.name))
	if own := g.keyAttrValue(el); own != "" {
		return "gx.FragmentID(" + prefix + ", " + strconv.Quote(name) + ", gx.InstanceKey(" + own + "))"
	}
	if key := g.keyExpr(); key != "" {
		return "gx.FragmentID(" + prefix + ", " + strconv.Quote(name) + ", " + key + ")"
	}
	return strconv.Quote(lowerFirst(g.name) + "-" + name)
}

// signalsAttrs returns the data-signals and instance attributes of the
// component root (REQ-ACT-05, REQ-ACT-06).
func (g *gen) signalsAttrs() []string {
	base := g.file.Package + "." + g.name
	var entries []string
	for _, s := range g.file.Signals {
		entries = append(entries, strconv.Quote(lowerFirst(s.Name))+": "+s.Default)
	}
	values := "map[string]any{" + strings.Join(entries, ", ") + "}"
	return []string{
		fmt.Sprintf("gx.Attr{Key: \"data-signals\", Value: gx.SignalJSON(%s, p.GxKey, %s), Kind: gx.AttrText}",
			strconv.Quote(base), values),
		fmt.Sprintf("gx.Attr{Key: \"data-gx-instance\", Value: gx.ScopeString(%s, p.GxKey), Kind: gx.AttrText}",
			strconv.Quote(base)),
	}
}

// declaresKey reports whether a fragment parameter list declares a key
// parameter first.
func declaresKey(params string) bool {
	parts := splitParams(params)
	return len(parts) > 0 && firstIdent(parts[0]) == "key"
}

// isURLAttr reports whether an attribute holds a URL. A browser reads the
// name in any letter case.
func isURLAttr(name string) bool {
	switch strings.ToLower(name) {
	case "href", "src", "action", "formaction":
		return true
	}
	return false
}

// boolAttrs are the HTML boolean attributes (REQ-AUT-08).
var boolAttrs = map[string]bool{
	"allowfullscreen": true, "async": true, "autofocus": true, "autoplay": true,
	"checked": true, "controls": true, "default": true, "defer": true,
	"disabled": true, "formnovalidate": true, "hidden": true, "inert": true,
	"ismap": true, "itemscope": true, "loop": true, "multiple": true,
	"muted": true, "nomodule": true, "novalidate": true, "open": true,
	"playsinline": true, "readonly": true, "required": true, "reversed": true,
	"selected": true,
}

func isBoolAttr(name string) bool { return boolAttrs[name] }

func upperFirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}
