package compiler

import (
	"bytes"
	"fmt"
	"github.com/alternayte/gx/internal/goload"
	"go/ast"
	goparser "go/parser"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"golang.org/x/tools/go/packages"
)

// typesResult holds the Go types of .gx expressions from one analysis pass.
type typesResult struct {
	// hints holds the diagnostics that do not fail a check
	// (REQ-ACT-17). Only CheckApp reports them.
	hints []Diagnostic
	// adapter is the adapter name of the app (REQ-ACT-09).
	adapter string
	types   map[any]types.Type
	quals   map[*File]map[int]map[string]bool // default identifiers owned by the declaring package
	// qualPkgs maps the package qualifiers of a default expression to
	// their import paths, so a call site in another package can import
	// them.
	qualPkgs   map[*File]map[int]map[string]string
	nodeIface  *types.Interface
	formIface  *types.Interface
	fieldIface *types.Interface
	errIface   *types.Interface
	stringer   *types.Interface
	propTypes  map[*File][]types.Type  // props field types, in declaration order
	routeFiles map[string][]byte       // generated route code, keyed by output path
	urlRoutes  map[string]bool         // package.Type of GET route structs
	routes     []*routeDef             // every route struct
	pkgs       []*packages.Package     // loaded packages
	routePages map[string]string       // package.Type of a route -> its page value
	pageRoutes map[types.Object]string // page var -> package.Type of its route
	routeKeys  map[string]bool         // package.Type of every route struct
	routeMeth  map[string]string       // package.Type of a route -> its method
	actions    map[string][]token.Position
	routeDefs  map[string]*routeDef // package.Type of a route -> its definition
	sigTypes   map[*File]map[string]types.Type
	sigActions map[string]bool // actions with signal-bound fields
	// typeDiags holds the type-check diagnostics of each .gx file, so an
	// incremental pass can keep the unchanged ones (NFR-05).
	typeDiags map[string][]Diagnostic
	exprTypes map[ast.Expr]types.Type
	// spreadOf holds what a spread of the form X.Attrs() spreads: the
	// form value of a route type or a form field (REQ-FRM-03).
	spreadOf    map[*Attr]spreadSource
	clientBy    map[*Attr]*clientSite
	clientSites []*clientSite
	scopedMap   map[*File]bool
	symbols     map[string][]Symbol    // typed identifiers per .gx file (REQ-DEV-08)
	goFset      *token.FileSet         // the shared file set of the loaded Go packages
	collections []contentCollection    // gx.Collection declarations (REQ-CNT-03)
	codeFiles   map[any]string         // resolved gx.CodeFile literals (REQ-CNT-05)
	islands     map[*Island]islandCode // generated code of each island (REQ-ISL-02)
}

// synthRef maps a synthetic probe file name to the .gx position to report.
type synthRef struct {
	file *File
	line int // 0 means keep the reported line and column
	col  int
	code string // default GX2000
}

type probe struct {
	file        *File
	synth       string
	sites       []any          // emission order of {expr} and expression attributes
	defs        map[int]string // props field index -> synthetic default probe name
	frags       []string       // synthetic names of the fragment scope probes
	clients     []*clientSite
	clientDiags []Diagnostic
	// topics counts the arguments of on:topic in the probe.
	topics int
	// spreads holds the spread attributes of the main probe, in the
	// order of their names _gxSpread0, _gxSpread1 and so on.
	spreads []*Attr
}

// analyze type-checks every .gx file in dirs. It generates shadow Go files in
// memory and never writes them to disk.
func (l *loader) analyze(root string, dirs []string) (*typesResult, []Diagnostic) {
	res := &typesResult{
		types:      map[any]types.Type{},
		quals:      map[*File]map[int]map[string]bool{},
		qualPkgs:   map[*File]map[int]map[string]string{},
		routeFiles: map[string][]byte{},
		urlRoutes:  map[string]bool{},
		routePages: map[string]string{},
		pageRoutes: map[types.Object]string{},
		routeKeys:  map[string]bool{},
		routeMeth:  map[string]string{},
		actions:    map[string][]token.Position{},
		routeDefs:  map[string]*routeDef{},
		propTypes:  map[*File][]types.Type{},
		sigTypes:   map[*File]map[string]types.Type{},
		sigActions: map[string]bool{},
		typeDiags:  map[string][]Diagnostic{},
		exprTypes:  map[ast.Expr]types.Type{},
		spreadOf:   map[*Attr]spreadSource{},
		clientBy:   map[*Attr]*clientSite{},
		scopedMap:  map[*File]bool{},
		symbols:    map[string][]Symbol{},
		adapter:    l.adapter,
	}
	if res.adapter == "" {
		res.adapter = adapterOf(root)
	}
	if findModule(root) == nil {
		return res, nil
	}
	refs := map[string]synthRef{}
	parseProbe := map[string]*probe{}
	overlay := map[string][]byte{}
	i := 0
	for _, dir := range dirs {
		p := l.load(dir)
		for base, f := range p.Files {
			if f.Package == "" || f.File == "" {
				continue
			}
			synth := fmt.Sprintf("gx%d", i)
			i++
			refs[synth] = synthRef{file: f}
			pr, src := buildProbe(l, p, f, synth)
			for _, fs := range pr.frags {
				refs[fs] = synthRef{file: f, code: CodeFragment}
			}
			refs[synth+"-t"] = synthRef{file: f, code: CodeTopic}
			path := filepath.Join(dir, base+"_gx.go")
			parseProbe[path] = pr
			overlay[path] = src
			for idx, name := range pr.defs {
				fld := f.Props[idx]
				refs[name] = synthRef{file: f, line: fld.At.Line, col: fld.At.Col}
			}
		}
	}
	// The generated file of an island on the disk can be older than its
	// props struct. The analysis reads the struct only, so the file is empty
	// here.
	for _, dir := range dirs {
		p := l.load(dir)
		for _, name := range islandNames(p) {
			isl := p.Islands[name]
			if isl.file.Package != "" {
				overlay[isl.goOutputPath()] = []byte("package " + isl.file.Package + "\n")
			}
		}
	}
	goLoader := &goload.Loader{Dir: root}
	pkgs, err := goLoader.Load(overlay)
	if err != nil {
		return res, nil
	}
	// First pass: render the route files, so a .gx view that names a
	// generated form type type-checks in the second pass (REQ-FRM-03).
	first := &typesResult{actions: map[string][]token.Position{}}
	first.collectActions(pkgs)
	// A route file on the disk can be older than its route types, too. The
	// second pass then reads the new file, so the dev symbol table lists
	// the types that this generate writes (REQ-DEV-04).
	firstRoutes, _ := collectRoutes(pkgs, first.actions, widgetInputs(pkgs), collectTools(pkgs))
	routeFiles := renderRouteFiles(firstRoutes)
	reload := hasFormRoute(firstRoutes)
	for path, src := range routeFiles {
		if onDisk, err := os.ReadFile(path); err != nil || !bytes.Equal(onDisk, src) {
			reload = true
		}
	}
	if reload {
		for path, src := range routeFiles {
			overlay[path] = src
		}
		if pkgs2, err := goLoader.Load(overlay); err == nil {
			pkgs = pkgs2
		}
	}
	res.pkgs = pkgs
	res.fillInterfaces(pkgs)
	if len(pkgs) > 0 {
		res.goFset = pkgs[0].Fset
	}

	var diags []Diagnostic
	for _, pkg := range pkgs {
		for _, e := range pkg.TypeErrors {
			d, ok := mapTypeError(refs, pkg.Fset.Position(e.Pos), e.Msg)
			if !ok {
				continue
			}
			diags = append(diags, d)
			res.typeDiags[d.File] = append(res.typeDiags[d.File], d)
		}
		for _, file := range pkg.Syntax {
			path := pkg.Fset.Position(file.Pos()).Filename
			pr, ok := parseProbe[path]
			if !ok {
				continue
			}
			l.collectTypes(res, pkg.TypesInfo, pkg.Fset, pkg.Types, file, pr)
			l.collectPropTypes(res, pkg.Types, pr)
		}
	}
	for _, pr := range parseProbe {
		for _, d := range pr.clientDiags {
			diags = append(diags, d)
			res.typeDiags[pr.file.File] = append(res.typeDiags[pr.file.File], d)
		}
		for _, site := range pr.clients {
			res.clientSites = append(res.clientSites, site)
			for _, d := range res.checkClientSite(site) {
				diags = append(diags, d)
				res.typeDiags[pr.file.File] = append(res.typeDiags[pr.file.File], d)
			}
		}
		for _, d := range res.adapterDiags(pr) {
			diags = append(diags, d)
			res.typeDiags[pr.file.File] = append(res.typeDiags[pr.file.File], d)
		}
	}
	res.collectActions(pkgs)
	res.collections = collectCollections(pkgs)
	diags = append(diags, l.checkCodeFiles(res, dirs)...)
	diags = append(diags, l.analyzeIslands(res, dirs)...)
	routes, rdiags := collectRoutes(pkgs, res.actions, widgetInputs(pkgs), collectTools(pkgs))
	res.routes = routes
	diags = append(diags, rdiags...)
	for _, d := range routes {
		key := d.pkg.PkgPath + "." + d.name
		res.routeKeys[key] = true
		res.routeDefs[key] = d
		if d.hasSignals {
			res.sigActions[key] = true
		}
		method, _, _ := strings.Cut(d.pattern, " ")
		res.routeMeth[key] = method
		if method == "GET" || method == "HEAD" {
			res.urlRoutes[key] = true
		}
	}
	res.routeFiles = renderRouteFiles(routes)
	diags = append(diags, res.checkMounted(pkgs)...)
	res.hints = append(l.updateHints(pkgs), topicHints(pkgs)...)
	diags = append(diags, checkDuplicatePatterns(routes)...)
	diags = append(diags, checkTools(routes)...)
	diags = append(diags, l.checkAttributes(res, dirs)...)
	diags = append(diags, l.checkActionInvocations(res, dirs)...)
	diags = append(diags, res.checkToastActions(pkgs)...)
	diags = append(diags, checkSignalRules(routes)...)
	diags = append(diags, l.checkSignals(dirs)...)
	diags = append(diags, l.checkSecrets(res, dirs)...)
	diags = append(diags, l.checkKeys(dirs)...)
	diags = append(diags, checkSafeHTML(refs, pkgs)...)
	diags = append(diags, checkEnums(pkgs)...)
	diags = append(diags, l.checkRuntimeClasses(dirs)...)
	diags = append(diags, checkTransitions(dirs, l)...)
	diags = append(diags, checkRoutePackages(pkgs)...)
	diags = append(diags, l.checkWidgets(res, pkgs, root)...)
	diags = append(diags, checkEventSecrets(pkgs)...)
	diags = append(diags, checkToolResultSecrets(pkgs)...)
	res.resolveContentMounts()
	return res, diags
}

// mapTypeError turns one type-check error position into a diagnostic. The
// position names a synthetic probe whose //line directives point at the .gx
// file (REQ-TLS-02).
func mapTypeError(refs map[string]synthRef, pos token.Position, msg string) (Diagnostic, bool) {
	ref, ok := refs[filepath.Base(pos.Filename)]
	if !ok {
		return Diagnostic{}, false
	}
	line, col := pos.Line, pos.Column
	if ref.line > 0 {
		line, col = ref.line, ref.col
	}
	code := ref.code
	if code == "" {
		code = CodeType
	}
	d := Diagnostic{
		Code: code,
		File: ref.file.File,
		Line: line,
		Col:  col,
		Msg:  msg,
	}
	if code == CodeTopic {
		// The probe gives the argument of on:topic to a function that
		// takes a gx.Topic.
		d.Msg = "the argument of on:topic is not a gx.Topic"
		// Go writes "(variable of type string)" or "(variable of
		// string type gx.Room)".
		if _, typ, ok := strings.Cut(msg, "(variable of "); ok {
			if typ, _, ok = strings.Cut(typ, ")"); ok {
				if i := strings.LastIndex(typ, "type "); i >= 0 {
					typ = typ[i+len("type "):]
				}
				d.Msg += ": it has the type " + typ
			}
		}
		d.Fix = "give the component a prop of type gx.Topic, and make the value with gx.TopicKey(c, key) in a loader"
	}
	if code == CodeFragment {
		d.Fix = "add the undefined name to the #fragment params"
		if name, ok := strings.CutPrefix(msg, "undefined: "); ok {
			d.Fix = "add " + name + " to the #fragment params"
		}
	}
	return d, true
}

// hasFormRoute reports whether any route is a form input (REQ-FRM-01).
func hasFormRoute(defs []*routeDef) bool {
	for _, d := range defs {
		if d.form {
			return true
		}
	}
	return false
}

// checkSafeHTML reports a conversion of a non-constant value to gx.SafeHTML
// unless the same line carries //gx:trusted (SI-01).
func checkSafeHTML(refs map[string]synthRef, pkgs []*packages.Package) []Diagnostic {
	var out []Diagnostic
	for _, pkg := range pkgs {
		for _, file := range pkg.Syntax {
			trusted := map[int]bool{}
			for _, cg := range file.Comments {
				for _, c := range cg.List {
					if strings.Contains(c.Text, "gx:trusted") {
						trusted[pkg.Fset.Position(c.Pos()).Line] = true
					}
				}
			}
			ast.Inspect(file, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok || len(call.Args) != 1 {
					return true
				}
				var obj types.Object
				switch fun := call.Fun.(type) {
				case *ast.Ident:
					obj = pkg.TypesInfo.Uses[fun]
				case *ast.SelectorExpr:
					obj = pkg.TypesInfo.Uses[fun.Sel]
				}
				if obj == nil || obj.Pkg() == nil || obj.Pkg().Path() != "github.com/alternayte/gx" || obj.Name() != "SafeHTML" {
					return true
				}
				if tv, ok := pkg.TypesInfo.Types[call.Args[0]]; ok && tv.Value != nil {
					return true // a constant string is trusted
				}
				pos := pkg.Fset.Position(call.Pos())
				if trusted[pos.Line] {
					return true
				}
				file := pos.Filename
				if ref, ok := refs[filepath.Base(pos.Filename)]; ok {
					file = ref.file.File
				}
				out = append(out, Diagnostic{
					Code: CodeTrustedHTML,
					File: file,
					Line: pos.Line,
					Col:  pos.Column,
					Msg:  "conversion to gx.SafeHTML needs //gx:trusted <reason>",
					Fix:  "add //gx:trusted <reason> on the same line",
				})
				return true
			})
		}
	}
	return out
}

// checkKeys reports a loop that needs a key and has none (REQ-AUT-14).
func (l *loader) checkKeys(dirs []string) []Diagnostic {
	var out []Diagnostic
	for _, dir := range dirs {
		p := l.load(dir)
		for _, f := range p.Files {
			walkNodes(f.Body, func(n Node) {
				c, ok := n.(*Control)
				if !ok || c.Kind != "for" {
					return
				}
				if loopNeedsKey(l, p, f, c.Body) && !loopHasKey(c.Body) {
					out = append(out, Diagnostic{
						Code: CodeLoopKey,
						File: f.File,
						Line: c.At.Line,
						Col:  c.At.Col,
						Msg:  "loop needs a key: add key={expr} or a #fragment with a key parameter",
					})
				}
				memo := map[*File]bool{}
				walkElementsKeyed(c.Body, false, func(el *Element, keyed bool) {
					qual, name, ok := componentTag(el.Name)
					if !ok {
						return
					}
					comp, childPkg, _ := resolveComponent(l, p, f, qual, name)
					if comp == nil || !componentScoped(l, childPkg, comp.File, comp, memo, map[*File]bool{}) {
						return
					}
					if keyed || elementHasKey(el) {
						return
					}
					out = append(out, Diagnostic{
						Code: CodeInstanceKey,
						File: f.File,
						Line: el.At.Line,
						Col:  el.At.Col,
						Msg:  "component <" + el.Name + "> has signals and renders in a loop; add key={expr} so each instance keeps its own signals",
					})
				})
			})
		}
	}
	return out
}

// elementHasKey reports whether an element carries key={expr}.
func elementHasKey(el *Element) bool {
	for i := range el.Attrs {
		if el.Attrs[i].Kind == AttrExpr && el.Attrs[i].Name == "key" {
			return true
		}
	}
	return false
}

// walkElementsKeyed calls fn for every element below ns with keyed set when
// an ancestor carries key={expr} or is a keyed fragment.
func walkElementsKeyed(ns []Node, keyed bool, fn func(*Element, bool)) {
	for _, n := range ns {
		switch t := n.(type) {
		case *Element:
			own := keyed || elementHasKey(t) || fragmentDeclaresKey(t)
			fn(t, keyed)
			walkElementsKeyed(t.Children, own, fn)
		case *Control:
			walkElementsKeyed(t.Body, keyed, fn)
			walkElementsKeyed(t.Else, keyed, fn)
			for _, c := range t.Cases {
				walkElementsKeyed(c.Body, keyed, fn)
			}
		}
	}
}

// fragmentDeclaresKey reports whether an element is a fragment whose first
// parameter is key.
func fragmentDeclaresKey(el *Element) bool {
	for i := range el.Attrs {
		if el.Attrs[i].Kind == AttrFragment {
			return declaresKey(el.Attrs[i].Value)
		}
	}
	return false
}

// loopNeedsKey reports whether the loop body holds a node that keeps client
// state: a form control, a component with signals or an island
// (REQ-AUT-14).
func loopNeedsKey(l *loader, p *Package, f *File, ns []Node) bool {
	needs := false
	walkElements(ns, func(el *Element) {
		switch strings.ToLower(el.Name) {
		case "input", "select", "textarea":
			needs = true
			return
		}
		if qual, name, ok := componentTag(el.Name); ok {
			// An island keeps state in the browser, as a component with
			// signals does.
			if comp, _, _ := resolveComponent(l, p, f, qual, name); comp != nil && (len(comp.File.Signals) > 0 || comp.Island != nil) {
				needs = true
			}
		}
	})
	return needs
}

// loopHasKey reports whether the loop body carries key={expr} or a fragment
// whose first parameter is key.
func loopHasKey(ns []Node) bool {
	found := false
	walkElements(ns, func(el *Element) {
		for i := range el.Attrs {
			a := &el.Attrs[i]
			if a.Kind == AttrExpr && a.Name == "key" {
				found = true
			}
			if a.Kind == AttrFragment && firstIdent(strings.TrimSpace(a.Value)) == "key" {
				found = true
			}
		}
	})
	return found
}

// checkSignals reports a server expression that reads a signal (REQ-AUT-15).
func (l *loader) checkSignals(dirs []string) []Diagnostic {
	var out []Diagnostic
	report := func(f *File, n Node) {
		switch t := n.(type) {
		case *Expr:
			if strings.Contains(t.Data, "$") {
				out = append(out, Diagnostic{Code: CodeSignal, File: f.File, Line: t.At.Line, Col: t.At.Col, Msg: "a signal is only valid in a client expression"})
			}
		case *Let:
			if strings.Contains(t.Expr, "$") {
				out = append(out, Diagnostic{Code: CodeSignal, File: f.File, Line: t.At.Line, Col: t.At.Col, Msg: "a signal is only valid in a client expression"})
			}
		case *Control:
			if strings.Contains(t.Header, "$") {
				out = append(out, Diagnostic{Code: CodeSignal, File: f.File, Line: t.At.Line, Col: t.At.Col, Msg: "a signal is only valid in a client expression"})
			}
		}
	}
	for _, dir := range dirs {
		p := l.load(dir)
		for _, f := range p.Files {
			walkNodes(f.Body, func(n Node) { report(f, n) })
		}
	}
	return out
}

// walkNodes calls fn for every body node below ns.
func walkNodes(ns []Node, fn func(Node)) {
	for _, n := range ns {
		fn(n)
		switch t := n.(type) {
		case *Element:
			walkNodes(t.Children, fn)
		case *Control:
			walkNodes(t.Body, fn)
			walkNodes(t.Else, fn)
			for _, c := range t.Cases {
				walkNodes(c.Body, fn)
			}
		}
	}
}

// isClientDirective reports whether an attribute holds a client expression
// (REQ-ACT-07).
func isClientDirective(name string) bool {
	if name == "show" || name == "text" {
		return true
	}
	for _, prefix := range []string{"bind:", "class:", "attr:", "on:"} {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return false
}

// checkAttributes reports context mistakes the probe cannot see: a class
// directive that is not a bool (REQ-AUT-10), a dynamic event attribute
// (REQ-AUT-12), a dynamic URL attribute (SI-02) and a non-gx.Style style
// (REQ-AUT-12).
func (l *loader) checkAttributes(res *typesResult, dirs []string) []Diagnostic {
	var out []Diagnostic
	for _, dir := range dirs {
		p := l.load(dir)
		for _, f := range p.Files {
			walkElements(f.Body, func(el *Element) {
				if _, _, isComp := componentTag(el.Name); isComp {
					return // component attributes are props
				}
				for i := range el.Attrs {
					a := &el.Attrs[i]
					if a.Kind != AttrExpr {
						continue
					}
					if strings.Contains(a.Value, "$") && !isClientDirective(a.Name) {
						out = append(out, Diagnostic{
							Code: CodeSignal,
							File: f.File,
							Line: a.At.Line,
							Col:  a.At.Col,
							Msg:  "a signal is only valid in a client expression",
						})
						continue
					}
					if _, ok := strings.CutPrefix(a.Name, "class:"); ok {
						if !strings.Contains(a.Value, "$") {
							if t := res.types[a]; t != nil && t.String() != "bool" {
								out = append(out, Diagnostic{
									Code: CodeType,
									File: f.File,
									Line: a.At.Line,
									Col:  a.At.Col,
									Msg:  "attribute " + Quoted(a.Name) + " needs a bool expression, got " + t.String(),
								})
							}
						}
						continue
					}
					// A boolean attribute of an imported element is present
					// or absent, so its expression is a bool (REQ-ISL-09).
					if el.boolAttrs[a.Name] && !strings.Contains(a.Value, "$") {
						if t := res.types[a]; t != nil && !isNamedUnderlying(t, types.Bool) && t.String() != "bool" {
							out = append(out, Diagnostic{
								Code: CodeType,
								File: f.File,
								Line: a.At.Line,
								Col:  a.At.Col,
								Msg:  "attribute " + Quoted(a.Name) + " of <" + el.elementTag + "> needs a bool expression, got " + t.String(),
							})
						}
						continue
					}
					// A browser reads an attribute name in any letter case.
					name := strings.ToLower(a.Name)
					if target, ok := strings.CutPrefix(name, "attr:"); ok {
						// attr: sets the attribute in the browser from a
						// client value, which no server check sees.
						switch {
						case strings.HasPrefix(target, "on"):
							out = append(out, Diagnostic{
								Code: CodeEventAttr,
								File: f.File,
								Line: a.At.Line,
								Col:  a.At.Col,
								Msg:  "directive " + Quoted(a.Name) + " cannot set an event attribute",
							})
						case isURLAttr(target):
							out = append(out, Diagnostic{
								Code: CodeURLAttr,
								File: f.File,
								Line: a.At.Line,
								Col:  a.At.Col,
								Msg:  "directive " + Quoted(a.Name) + " cannot set a URL attribute; use " + Quoted(target) + " with a typed route or gx.URL",
							})
						}
						continue
					}
					if isDirective(a.Name) {
						continue
					}
					if strings.HasPrefix(name, "on") {
						out = append(out, Diagnostic{
							Code: CodeEventAttr,
							File: f.File,
							Line: a.At.Line,
							Col:  a.At.Col,
							Msg:  "attribute " + Quoted(a.Name) + " cannot take an expression",
						})
						continue
					}
					if isURLAttr(a.Name) {
						if !res.isURLValue(res.types[a]) {
							out = append(out, Diagnostic{
								Code: CodeURLAttr,
								File: f.File,
								Line: a.At.Line,
								Col:  a.At.Col,
								Msg:  "attribute " + Quoted(a.Name) + " needs a typed route or gx.URL, not a dynamic string",
							})
						}
						continue
					}
					if name == "style" {
						if t := res.types[a]; t == nil || t.String() != "github.com/alternayte/gx.Style" {
							out = append(out, Diagnostic{
								Code: CodeType,
								File: f.File,
								Line: a.At.Line,
								Col:  a.At.Col,
								Msg:  "attribute \"style\" needs a gx.Style value",
							})
						}
					}
				}
			})
		}
	}
	return out
}

// walkElements calls fn for every element below ns.
func walkElements(ns []Node, fn func(*Element)) {
	for _, n := range ns {
		switch t := n.(type) {
		case *Element:
			fn(t)
			walkElements(t.Children, fn)
		case *Control:
			walkElements(t.Body, fn)
			walkElements(t.Else, fn)
			for _, c := range t.Cases {
				walkElements(c.Body, fn)
			}
		}
	}
}

// collectTypes reads the types of the probe sites and the package-owned
// identifiers of every default expression.
func (l *loader) collectTypes(res *typesResult, info *types.Info, fset *token.FileSet, tpkg *types.Package, file *ast.File, pr *probe) {
	var exprs []ast.Expr
	ast.Inspect(file, func(n ast.Node) bool {
		if gd, ok := n.(*ast.GenDecl); ok && gd.Tok == token.VAR {
			l.collectSignalTypes(res, info, fset, pr.file, gd)
			return true
		}
		as, ok := n.(*ast.AssignStmt)
		if !ok || as.Tok != token.ASSIGN || len(as.Lhs) != 1 || len(as.Rhs) != 1 {
			return true
		}
		if id, ok := as.Lhs[0].(*ast.Ident); ok && id.Name == "_" {
			exprs = append(exprs, as.Rhs[0])
		}
		return true
	})
	for expr, tv := range info.Types {
		res.exprTypes[expr] = tv.Type
	}
	res.collectSpreads(info, file, pr)
	// The site ASTs must come from the probe file so that TypesInfo has
	// their types. The probe preserves site order, so one counter each
	// for expressions and for statement blocks rebinds them.
	var blocks []*ast.BlockStmt
	ast.Inspect(file, func(n ast.Node) bool {
		if lit, ok := n.(*ast.FuncLit); ok && lit.Body != nil {
			blocks = append(blocks, lit.Body)
		}
		return true
	})
	for _, site := range pr.clients {
		res.clientBy[site.attr] = site
	}
	blockIdx := 0
	for i, siteAny := range pr.sites {
		if i < len(exprs) {
			if tv, ok := info.Types[exprs[i]]; ok {
				res.types[siteAny] = tv.Type
			}
		}
		a, ok := siteAny.(*Attr)
		if !ok {
			continue
		}
		cs := res.clientBy[a]
		if cs == nil || cs.block {
			continue
		}
		if i < len(exprs) {
			cs.node = exprs[i]
		}
	}
	for _, site := range pr.clients {
		if !site.block {
			continue
		}
		if blockIdx < len(blocks) {
			site.node = blocks[blockIdx]
		}
		blockIdx++
	}
	for idx, name := range pr.defs {
		names := map[string]bool{}
		pkgs := map[string]string{}
		for ident, obj := range info.Uses {
			if filepath.Base(fset.Position(ident.Pos()).Filename) != name {
				continue
			}
			// An import qualifier belongs to the file, not to the
			// package: it keeps its name at the call site.
			if pn, ok := obj.(*types.PkgName); ok {
				pkgs[pn.Name()] = pn.Imported().Path()
				continue
			}
			if obj.Pkg() != nil && obj.Pkg() == tpkg {
				names[obj.Name()] = true
			}
		}
		if len(pkgs) > 0 {
			if res.qualPkgs[pr.file] == nil {
				res.qualPkgs[pr.file] = map[int]map[string]string{}
			}
			res.qualPkgs[pr.file][idx] = pkgs
		}
		if len(names) == 0 {
			continue
		}
		if res.quals[pr.file] == nil {
			res.quals[pr.file] = map[int]map[string]bool{}
		}
		res.quals[pr.file][idx] = names
	}
	res.symbols[pr.file.File] = collectSymbols(res.symbols[pr.file.File], info, fset, pr, tpkg, res)
}

// collectSymbols records one Symbol per identifier in a //line-mapped
// region of the probe, so its position is the .gx position (REQ-DEV-08).
func collectSymbols(dst []Symbol, info *types.Info, fset *token.FileSet, pr *probe, tpkg *types.Package, res *typesResult) []Symbol {
	qual := func(p *types.Package) string { return p.Name() }
	add := func(ident *ast.Ident, obj types.Object) {
		if strings.HasPrefix(ident.Name, "_") {
			return
		}
		pos := fset.PositionFor(ident.Pos(), true)
		unadj := fset.PositionFor(ident.Pos(), false)
		if pos.Filename == unadj.Filename {
			return // the generated region: no //line directive
		}
		sym := Symbol{
			File: pr.file.File, Line: pos.Line, Col: pos.Column,
			EndCol: pos.Column + len(ident.Name), Text: ident.Name,
		}
		if t := info.TypeOf(ident); t != nil {
			sym.Type = types.TypeString(t, qual)
		}
		if obj != nil {
			var p token.Position
			switch {
			case obj.Pkg() == tpkg:
				p = fset.PositionFor(obj.Pos(), true)
			case res.goFset != nil:
				p = res.goFset.Position(obj.Pos())
			default:
				p = fset.PositionFor(obj.Pos(), true)
			}
			if p.IsValid() {
				genBase := strings.TrimSuffix(filepath.Base(pr.file.File), ".gx") + "_gx.go"
				if filepath.Base(p.Filename) != genBase {
					sym.ObjectFile, sym.ObjectLine, sym.ObjectCol = p.Filename, p.Line, p.Column
				}
			}
		}
		for _, have := range dst {
			if have.Line == sym.Line && have.Col == sym.Col {
				return
			}
		}
		dst = append(dst, sym)
	}
	for ident, obj := range info.Uses {
		add(ident, obj)
	}
	for ident, obj := range info.Defs {
		add(ident, obj)
	}
	sort.Slice(dst, func(i, j int) bool {
		if dst[i].Line != dst[j].Line {
			return dst[i].Line < dst[j].Line
		}
		return dst[i].Col < dst[j].Col
	})
	return dst
}

// collectPropTypes records the Go type of every props field from the probe
// struct, in declaration order (REQ-FRM-03).
func (l *loader) collectPropTypes(res *typesResult, tpkg *types.Package, pr *probe) {
	name := componentName(pr.file) + "Props"
	if tpkg == nil {
		return
	}
	obj := tpkg.Scope().Lookup(name)
	if obj == nil {
		return
	}
	named, ok := obj.Type().(*types.Named)
	if !ok {
		return
	}
	st, ok := named.Underlying().(*types.Struct)
	if !ok {
		return
	}
	out := make([]types.Type, st.NumFields())
	for i := 0; i < st.NumFields(); i++ {
		out[i] = st.Field(i).Type()
	}
	res.propTypes[pr.file] = out
}

// collectSignalTypes records the Go type of every gx signal declaration in
// a probe file, keyed by the lower-first signal name (REQ-ACT-03).
func (l *loader) collectSignalTypes(res *typesResult, info *types.Info, fset *token.FileSet, f *File, gd *ast.GenDecl) {
	for _, spec := range gd.Specs {
		vs, ok := spec.(*ast.ValueSpec)
		if !ok {
			continue
		}
		for _, id := range vs.Names {
			name, ok := strings.CutPrefix(id.Name, "_gxSig_")
			if !ok {
				continue
			}
			obj, _ := info.Defs[id].(*types.Var)
			if obj == nil {
				continue
			}
			if res.sigTypes[f] == nil {
				res.sigTypes[f] = map[string]types.Type{}
			}
			res.sigTypes[f][lowerFirst(name)] = obj.Type()
		}
	}
}

// spreadSource is what one spread X.Attrs() spreads. form is the
// package.Type key of the route type of a form value, or "". field is true
// for a form field.
type spreadSource struct {
	form  string
	field bool
}

// collectSpreads reads the type of X of each probed spread X.Attrs(): a
// generated form value of a route type, or a form field.
func (r *typesResult) collectSpreads(info *types.Info, file *ast.File, pr *probe) {
	if len(pr.spreads) == 0 || r.formIface == nil {
		return
	}
	ast.Inspect(file, func(n ast.Node) bool {
		as, ok := n.(*ast.AssignStmt)
		if !ok || as.Tok != token.DEFINE || len(as.Lhs) != 1 || len(as.Rhs) != 1 {
			return true
		}
		id, ok := as.Lhs[0].(*ast.Ident)
		if !ok || !strings.HasPrefix(id.Name, "_gxSpread") {
			return true
		}
		idx, err := strconv.Atoi(strings.TrimPrefix(id.Name, "_gxSpread"))
		if err != nil || idx >= len(pr.spreads) {
			return true
		}
		call, ok := as.Rhs[0].(*ast.CallExpr)
		if !ok || len(call.Args) != 0 {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "Attrs" {
			return true
		}
		tv, ok := info.Types[sel.X]
		if !ok || tv.Type == nil {
			return true
		}
		switch {
		case types.Implements(tv.Type, r.formIface):
			if key := namedTypeKey(tv.Type); strings.HasSuffix(key, "Form") {
				r.spreadOf[pr.spreads[idx]] = spreadSource{form: strings.TrimSuffix(key, "Form")}
			}
		case r.fieldIface != nil && types.Implements(tv.Type, r.fieldIface):
			r.spreadOf[pr.spreads[idx]] = spreadSource{field: true}
		}
		return true
	})
}

// fillInterfaces finds the gx.Node interface and builds the error and
// fmt.Stringer interfaces.
func (r *typesResult) fillInterfaces(pkgs []*packages.Package) {
	seen := map[string]bool{}
	var visit func(p *packages.Package)
	visit = func(p *packages.Package) {
		if p == nil || seen[p.PkgPath] {
			return
		}
		seen[p.PkgPath] = true
		if p.PkgPath == "github.com/alternayte/gx" && p.Types != nil {
			if obj := p.Types.Scope().Lookup("Node"); obj != nil {
				r.nodeIface, _ = obj.Type().Underlying().(*types.Interface)
			}
			if obj := p.Types.Scope().Lookup("FormValue"); obj != nil {
				r.formIface, _ = obj.Type().Underlying().(*types.Interface)
			}
			if obj := p.Types.Scope().Lookup("FieldView"); obj != nil {
				r.fieldIface, _ = obj.Type().Underlying().(*types.Interface)
			}
		}
		for _, imp := range p.Imports {
			visit(imp)
		}
	}
	for _, p := range pkgs {
		visit(p)
	}
	r.errIface = types.Universe.Lookup("error").Type().Underlying().(*types.Interface)
	str := types.NewInterfaceType([]*types.Func{
		types.NewFunc(token.NoPos, nil, "String", types.NewSignatureType(
			nil, nil, nil, nil,
			types.NewTuple(types.NewParam(token.NoPos, nil, "", types.Typ[types.String])),
			false)),
	}, nil)
	str.Complete()
	r.stringer = str
}

// isURLValue reports whether a value of type t can stand in an href, src,
// action or formaction attribute (REQ-RTE-05). A route type that is not a
// GET route never qualifies, even though every route has a URL method.
func (r *typesResult) isURLValue(t types.Type) bool {
	if t == nil {
		return false
	}
	if t.String() == "github.com/alternayte/gx.URL" {
		return true
	}
	if _, ok := t.(*types.Named); ok {
		if key := namedTypeKey(t); key != "" && r.routeKeys[key] {
			return r.urlRoutes[key]
		}
	}
	sel := types.NewMethodSet(t).Lookup(nil, "URL")
	if sel == nil {
		return false
	}
	sig, ok := sel.Obj().Type().(*types.Signature)
	if !ok || sig.Params().Len() != 0 || sig.Results().Len() != 1 {
		return false
	}
	return sig.Results().At(0).Type().String() == "string"
}

// renderable reports whether a value of type t can become text.
func (r *typesResult) renderable(t types.Type) bool {
	if t == nil {
		return false
	}
	if b, ok := t.Underlying().(*types.Basic); ok {
		info := b.Info()
		return info&(types.IsBoolean|types.IsInteger|types.IsFloat|types.IsString) != 0
	}
	if r.errIface != nil && types.Implements(t, r.errIface) {
		return true
	}
	return r.stringer != nil && types.Implements(t, r.stringer)
}

// isNode reports whether a value of type t is a gx.Node.
func (r *typesResult) isNode(t types.Type) bool {
	return r.nodeIface != nil && t != nil && types.Implements(t, r.nodeIface)
}

// buildProbe returns a shadow Go file for f. The file declares the props
// type and the component function so that callers type-check, and probes
// every server expression and default. It is never written to disk.
func buildProbe(l *loader, pkg *Package, f *File, synth string) (*probe, []byte) {
	pr := &probe{file: f, synth: synth, defs: map[int]string{}}
	var b bytes.Buffer
	b.WriteString("// Code generated by gx for type checking. DO NOT EDIT.\n\n")
	fmt.Fprintf(&b, "package %s\n\n", f.Package)
	b.WriteString("import (\n")
	b.WriteString("\tgx \"github.com/alternayte/gx\"\n")
	for _, im := range f.Imports {
		if importPath(im.Raw) == "github.com/alternayte/gx" {
			continue
		}
		fmt.Fprintf(&b, "\t%s\n", im.Raw)
	}
	b.WriteString(")\n\n")
	name := componentName(f)
	fmt.Fprintf(&b, "type %sProps struct {\n", name)
	for _, fld := range f.Props {
		lineDirective(&b, synth, fld.At)
		fmt.Fprintf(&b, "%s %s\n", fld.Name, fld.Type)
	}
	b.WriteString("}\n\n")
	fmt.Fprintf(&b, "func %s(p %sProps) gx.Node { return nil }\n\n", name, name)
	w := &probeWriter{l: l, pkg: pkg, file: f, synth: synth, pr: pr, b: &b, record: true, scopes: newProbeScopes()}
	fmt.Fprintf(&b, "func _gxProbe%s(p %sProps) {\n", name, name)
	writeSignalDecls(&b, synth, f, true)
	writeRefDecls(&b, f)
	for idx, fld := range f.Props {
		if !fld.HasDefault {
			continue
		}
		ds := fmt.Sprintf("%s-d%d", synth, idx)
		pr.defs[idx] = ds
		fmt.Fprintf(&b, "//line %s:1:1\nvar _ %s = %s\n", ds, fld.Type, fld.Default)
	}
	w.nodes(f.Body)
	b.WriteString("}\n")
	for i, el := range fragmentElements(f.Body) {
		fragSynth := fmt.Sprintf("%s-f%d", synth, i)
		pr.frags = append(pr.frags, fragSynth)
		fmt.Fprintf(&b, "\n//line %s:%d:1\nfunc _gxFrag%s_%d() {\n", fragSynth, el.At.Line, synth, i)
		fmt.Fprintf(&b, "//line %s:%d:1\nvar p %sProps\nvar _ = p\n", fragSynth, el.At.Line, name)
		writeSignalDecls(&b, fragSynth, f, false)
		writeRefDecls(&b, f)
		for _, param := range splitParams(fragmentParams(el)) {
			if ident := firstIdent(param); ident != "" && ident != "_" {
				fmt.Fprintf(&b, "//line %s:%d:1\nvar %s\nvar _ = %s\n", fragSynth, el.At.Line, param, ident)
			}
		}
		fw := &probeWriter{l: l, pkg: pkg, file: f, synth: fragSynth, pr: pr, b: &b, scopes: newProbeScopes()}
		fw.fragmentBody(el)
		b.WriteString("}\n")
	}
	return pr, b.Bytes()
}

// writeRefDecls declares one probe variable per gx.SignalRef prop so a
// client expression that reads the prop type-checks as its element type
// (REQ-ACT-07).
func writeRefDecls(b *bytes.Buffer, f *File) {
	for _, p := range f.Props {
		elem, ok := signalRefArg(p.Type)
		if !ok {
			continue
		}
		fmt.Fprintf(b, "var _gxRef_%s %s\n", p.Name, elem)
	}
}

// writeSignalDecls declares one probe variable per signal so client
// expressions type-check (REQ-ACT-03). The main probe uses the initial
// value, which may read p; a fragment probe only needs the type.
func writeSignalDecls(b *bytes.Buffer, synth string, f *File, withDefault bool) {
	for i, s := range f.Signals {
		ds := fmt.Sprintf("%s-s%d", synth, i)
		if withDefault && s.HasDefault {
			fmt.Fprintf(b, "//line %s:%d:1\nvar _gxSig_%s %s = %s\n", ds, s.At.Line, s.Name, s.Type, s.Default)
			continue
		}
		fmt.Fprintf(b, "//line %s:%d:1\nvar _gxSig_%s %s\n", ds, s.At.Line, s.Name, s.Type)
	}
}

type probeWriter struct {
	l      *loader
	pkg    *Package
	file   *File
	synth  string
	pr     *probe
	b      *bytes.Buffer
	record bool
	// scopes holds the names that the probe has declared in the
	// surrounding blocks. A fragment param that a scope already has is
	// not declared again (REQ-AUT-13).
	scopes []map[string]bool
}

// fragmentBody probes the body of a fragment element. It does not record
// sites: the fragment scope probe only reports free variables (GX2008).
func (w *probeWriter) fragmentBody(el *Element) {
	for i := range el.Attrs {
		a := &el.Attrs[i]
		switch a.Kind {
		case AttrExpr:
			if needsClient(a.Name, a.Value) {
				w.client(a)
				continue
			}
			writeProbeExpr(w.b, a.Value, a.ValueAt, w.synth, w.pr, a, w.record)
		case AttrSpread:
			writeProbeSpread(w.b, a.Value, a.ValueAt, w.synth)
		}
	}
	w.nodes(el.Children)
}

// client probes one client expression attribute and records its site
// (REQ-ACT-07).
func (w *probeWriter) client(a *Attr) {
	refs := map[string]bool{}
	for name := range signalRefProps(w.file) {
		refs[name] = true
	}
	rewritten, err := rewriteClient(a.Value, refs)
	if err != nil {
		w.clientDiag(a, "cannot parse the client expression: "+err.Error())
		return
	}
	node, block, err := parseClient(rewritten)
	if err != nil {
		w.clientDiag(a, "cannot parse the client expression: "+err.Error())
		return
	}
	site := &clientSite{file: w.file, attr: a, node: node, block: block}
	w.pr.clients = append(w.pr.clients, site)
	w.topic(a)
	col := a.ValueAt.Col - 4
	if col < 1 {
		col = 1
	}
	if block {
		fmt.Fprintf(w.b, "//line %s:%d:%d\nfunc() {\n%s\n}()\n", w.synth, a.ValueAt.Line, col, rewritten)
		return
	}
	w.pr.sites = append(w.pr.sites, a)
	fmt.Fprintf(w.b, "//line %s:%d:%d\n_=%s\n", w.synth, a.ValueAt.Line, col, rewritten)
}

// topic probes the argument of an on:topic directive (REQ-ACT-22). The
// argument is an expression of the server: the probe declares it, so a type
// error reports at its place, and the main probe gives it to a function that
// takes a gx.Topic, under a name of its own: a value of a different type is
// GX4015. The lines have no "_ =": the sites of the probe are those.
func (w *probeWriter) topic(a *Attr) {
	arg, ok := topicArg(a.Name)
	if !ok || arg == "" {
		return
	}
	name := fmt.Sprintf("_gxTopic%d", w.pr.topics)
	w.pr.topics++
	line, col := a.At.Line, a.At.Col+len("on:topic(")
	// Each name starts its line, so a diagnostic has its column.
	fmt.Fprintf(w.b, "%s := (\n//line %s:%d:%d\n%s)\n", name, w.synth, line, col, arg)
	if !w.record {
		fmt.Fprintf(w.b, "func(any) {}(%s)\n", name)
		return
	}
	fmt.Fprintf(w.b, "func(gx.Topic) {}(\n//line %s-t:%d:%d\n%s)\n", w.synth, line, col, name)
}

// clientDiag records a diagnostic that the probe cannot type-check.
func (w *probeWriter) clientDiag(a *Attr, msg string) {
	w.pr.clientDiags = append(w.pr.clientDiags, Diagnostic{
		Code: CodeType,
		File: w.file.File,
		Line: a.ValueAt.Line,
		Col:  a.ValueAt.Col,
		Msg:  msg,
	})
}

func (w *probeWriter) nodes(ns []Node) {
	for _, n := range ns {
		switch t := n.(type) {
		case *Expr:
			writeProbeExpr(w.b, t.Data, t.DataAt, w.synth, w.pr, t, w.record)
		case *Element:
			w.fragmentElement(t)
		case *Let:
			if strings.Contains(t.Expr, "$") {
				continue
			}
			lineDirective(w.b, w.synth, t.At)
			fmt.Fprintf(w.b, "%s := %s\n", t.Name, t.Expr)
			w.declare(t.Name)
		case *Control:
			w.control(t)
		}
	}
}

// fragmentElement probes one element. A fragment element with parameters
// opens a block and declares each parameter that the surrounding scope does
// not already hold. The scope probe of the fragment checks the body with
// only the params in scope, to find free variables (GX2008); the component
// probe checks the body with the same params, so an expression that reads
// one type-checks with the type of the param (REQ-AUT-13). A param that
// shares the name of an outer value is not declared again: the call site of
// the fragment passes that value, so the probe keeps it used.
func (w *probeWriter) fragmentElement(t *Element) {
	var declared []string
	for _, param := range splitParams(fragmentParams(t)) {
		if ident := firstIdent(param); ident != "" && ident != "_" && !w.inScope(ident) {
			declared = append(declared, param)
		}
	}
	if len(declared) == 0 {
		w.element(t)
		return
	}
	fmt.Fprintf(w.b, "{\n")
	w.push()
	for _, param := range declared {
		ident := firstIdent(param)
		fmt.Fprintf(w.b, "var %s\nvar _ = %s\n", param, ident)
		w.declare(ident)
	}
	w.element(t)
	w.pop()
	w.b.WriteString("}\n")
}

// newProbeScopes returns the scope stack of one probe. The probe function
// always has p in scope (REQ-AUT-13).
func newProbeScopes() []map[string]bool {
	return []map[string]bool{{"p": true}}
}

func (w *probeWriter) push() { w.scopes = append(w.scopes, map[string]bool{}) }
func (w *probeWriter) pop()  { w.scopes = w.scopes[:len(w.scopes)-1] }

func (w *probeWriter) declare(name string) {
	w.scopes[len(w.scopes)-1][name] = true
}

func (w *probeWriter) inScope(name string) bool {
	for i := len(w.scopes) - 1; i >= 0; i-- {
		if w.scopes[i][name] {
			return true
		}
	}
	return false
}

// controlHeaderNames returns the names that a control header declares with
// := or range, so the probe keeps them in scope in the body (REQ-AUT-13).
func controlHeaderNames(kind, header string) []string {
	var src string
	switch kind {
	case "if":
		src = "package p\nfunc _() { if " + header + " {} }"
	case "for":
		src = "package p\nfunc _() { for " + header + " {} }"
	case "switch":
		src = "package p\nfunc _() { switch " + header + " {} }"
	default:
		return nil
	}
	file, err := goparser.ParseFile(token.NewFileSet(), "", src, 0)
	if err != nil {
		return nil
	}
	var names []string
	ast.Inspect(file, func(n ast.Node) bool {
		switch t := n.(type) {
		case *ast.AssignStmt:
			if t.Tok != token.DEFINE {
				return true
			}
			for _, lhs := range t.Lhs {
				if id, ok := lhs.(*ast.Ident); ok && id.Name != "_" {
					names = append(names, id.Name)
				}
			}
		case *ast.RangeStmt:
			if t.Tok != token.DEFINE {
				return true
			}
			for _, e := range []ast.Expr{t.Key, t.Value} {
				if id, ok := e.(*ast.Ident); ok && id.Name != "_" {
					names = append(names, id.Name)
				}
			}
		}
		return true
	})
	return names
}

// element probes the attributes and children of one element in the scope
// that surrounds it.
func (w *probeWriter) element(t *Element) {
	for i := range t.Attrs {
		a := &t.Attrs[i]
		switch a.Kind {
		case AttrExpr:
			if needsClient(a.Name, a.Value) {
				w.client(a)
				continue
			}
			writeProbeExpr(w.b, a.Value, a.ValueAt, w.synth, w.pr, a, w.record)
		case AttrSpread:
			if w.record && writeProbeSpreadSite(w.b, a.Value, a.At, w.synth, len(w.pr.spreads)) {
				w.pr.spreads = append(w.pr.spreads, a)
				continue
			}
			writeProbeSpread(w.b, a.Value, a.ValueAt, w.synth)
		}
	}
	if t.HasRaw {
		return
	}
	if w.slots(t) {
		return
	}
	w.nodes(t.Children)
}

// slots probes the children of a component element. A gx.Slot[T] slot binds
// its let value with type T, so its body is checked in that scope.
func (w *probeWriter) slots(el *Element) bool {
	qual, name, ok := componentTag(el.Name)
	if !ok {
		return false
	}
	comp, _, _ := resolveComponent(w.l, w.pkg, w.file, qual, name)
	if comp == nil {
		return false
	}
	var rest []Node
	for _, child := range el.Children {
		slotEl, ok := child.(*Element)
		if ok && strings.HasPrefix(slotEl.Name, ":") {
			if prop, found := findProp(comp, strings.TrimPrefix(slotEl.Name, ":")); found {
				if elem, ok := slotTypeArg(prop.Type); ok {
					fmt.Fprintf(w.b, "var _ = func(%s %s) {\n", slotLetName(slotEl), elem)
					w.push()
					w.declare(slotLetName(slotEl))
					w.nodes(slotEl.Children)
					w.pop()
					fmt.Fprintf(w.b, "}\n")
					continue
				}
			}
		}
		rest = append(rest, child)
	}
	w.nodes(rest)
	return true
}

func (w *probeWriter) control(c *Control) {
	lineDirective(w.b, w.synth, c.At)
	switch c.Kind {
	case "if":
		fmt.Fprintf(w.b, "if %s {\n", c.Header)
		w.push()
		for _, name := range controlHeaderNames(c.Kind, c.Header) {
			w.declare(name)
		}
		w.nodes(c.Body)
		w.b.WriteString("}")
		if len(c.Else) > 0 {
			w.b.WriteString(" else {\n")
			w.nodes(c.Else)
			w.b.WriteString("}")
		}
		w.b.WriteString("\n")
		w.pop()
	case "for":
		fmt.Fprintf(w.b, "for %s {\n", c.Header)
		w.push()
		for _, name := range controlHeaderNames(c.Kind, c.Header) {
			w.declare(name)
		}
		w.nodes(c.Body)
		w.b.WriteString("}\n")
		w.pop()
	case "switch":
		fmt.Fprintf(w.b, "switch %s {\n", c.Header)
		w.push()
		for _, name := range controlHeaderNames(c.Kind, c.Header) {
			w.declare(name)
		}
		for _, cs := range c.Cases {
			if cs.IsDefault {
				w.b.WriteString("default:\n")
			} else {
				fmt.Fprintf(w.b, "case %s:\n", cs.Header)
			}
			w.nodes(cs.Body)
		}
		w.b.WriteString("}\n")
		w.pop()
	}
}

func writeProbeExpr(b *bytes.Buffer, expr string, at Pos, synth string, pr *probe, site any, record bool) {
	expr = strings.TrimSpace(expr)
	if expr == "" || strings.Contains(expr, "$") || at.Line <= 0 {
		return
	}
	if record {
		pr.sites = append(pr.sites, site)
		// The prefix "_=" is two columns wide, so the expression starts
		// at the column the directive names.
		col := at.Col - 2
		if col < 1 {
			col = 1
		}
		fmt.Fprintf(b, "//line %s:%d:%d\n_=%s\n", synth, at.Line, col, expr)
		return
	}
	const prefix = "var _ = "
	col := at.Col - len(prefix)
	if col < 1 {
		col = 1
	}
	fmt.Fprintf(b, "//line %s:%d:%d\n%s%s\n", synth, at.Line, col, prefix, expr)
}

// writeProbeSpreadSite probes a spread X.Attrs() under a name, so that the
// analysis finds the type of X: a form value or a form field (REQ-FRM-03,
// REQ-ACT-18). X is a chain of names, which the generated code reads as it
// is. It writes nothing and reports false for each other spread. at is the
// position of the attribute, the brace of {...X.Attrs()}.
func writeProbeSpreadSite(b *bytes.Buffer, expr string, at Pos, synth string, n int) bool {
	expr = strings.TrimSpace(expr)
	if !spreadSiteRe.MatchString(expr) || at.Line <= 0 {
		return false
	}
	prefix := fmt.Sprintf("_gxSpread%d := ", n)
	col := at.Col + len("{...") - len(prefix)
	if col < 1 {
		col = 1
	}
	fmt.Fprintf(b, "//line %s:%d:%d\n%s%s\nvar _ = _gxSpread%d\n", synth, at.Line, col, prefix, expr, n)
	return true
}

// spreadSiteRe matches a spread that writeProbeSpreadSite probes.
var spreadSiteRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*(\.[A-Za-z_][A-Za-z0-9_]*)*\.Attrs\(\)$`)

func writeProbeSpread(b *bytes.Buffer, expr string, at Pos, synth string) {
	expr = strings.TrimSpace(expr)
	if expr == "" || strings.Contains(expr, "$") || at.Line <= 0 {
		return
	}
	const prefix = "var _ gx.Attrs = "
	col := at.Col - len(prefix)
	if col < 1 {
		col = 1
	}
	fmt.Fprintf(b, "//line %s:%d:%d\n%s%s\n", synth, at.Line, col, prefix, expr)
}

func lineDirective(b *bytes.Buffer, synth string, at Pos) {
	if at.Line <= 0 {
		return
	}
	col := at.Col
	if col <= 0 {
		col = 1
	}
	fmt.Fprintf(b, "//line %s:%d:%d\n", synth, at.Line, col)
}

// canonicalPath resolves symlinks in the enclosing directory so that overlay
// keys match the paths go/packages reports.
func canonicalPath(path string) string {
	dir, err := filepath.EvalSymlinks(filepath.Dir(path))
	if err != nil {
		return path
	}
	return filepath.Join(dir, filepath.Base(path))
}

// componentName returns the component name of f: the file base name.
func componentName(f *File) string {
	base := filepath.Base(f.File)
	return strings.TrimSuffix(base, ".gx")
}

func importPath(raw string) string {
	_, path, _ := splitImport(raw)
	return path
}
