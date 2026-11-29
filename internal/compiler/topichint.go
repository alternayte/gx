package compiler

import (
	"go/ast"
	"go/constant"
	"go/types"
	"sort"
	"strings"

	"golang.org/x/tools/go/packages"
)

// topicCall is one call of gx.TopicKey or of App.Publish with its key.
type topicCall struct {
	key   string
	known bool // the key is a constant
	pos   ast.Node
	pkg   *packages.Package
}

// topicHints returns a hint for each constant topic key that gx.TopicKey
// makes and that no App.Publish call names, and for each constant key of a
// Publish call that no gx.TopicKey call makes: no page listens to it
// (REQ-ACT-17, REQ-ACT-22). A key that is not a constant can be each key:
// a side with such a key gives no hint for the other side.
func topicHints(pkgs []*packages.Package) []Diagnostic {
	var made, published []topicCall
	for _, pkg := range pkgs {
		for _, file := range pkg.Syntax {
			if strings.HasSuffix(pkg.Fset.PositionFor(file.Pos(), false).Filename, "_gx.go") {
				continue
			}
			ast.Inspect(file, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok || len(call.Args) != 2 {
					return true
				}
				var list *[]topicCall
				switch gxFuncName(pkg, call.Fun) {
				case "TopicKey":
					list = &made
				case "App.Publish":
					list = &published
				default:
					return true
				}
				c := topicCall{pos: call, pkg: pkg}
				if tv, ok := pkg.TypesInfo.Types[call.Args[1]]; ok && tv.Value != nil && tv.Value.Kind() == constant.String {
					c.key, c.known = constant.StringVal(tv.Value), true
				}
				*list = append(*list, c)
				return true
			})
		}
	}
	var out []Diagnostic
	hint := func(c topicCall, msg string) {
		pos := c.pkg.Fset.Position(c.pos.Pos())
		out = append(out, Diagnostic{Code: CodeTopicKey, File: pos.Filename, Line: pos.Line, Col: pos.Column, Msg: msg, Hint: true})
	}
	for _, c := range made {
		if c.known && !hasTopicKey(published, c.key) {
			hint(c, "the topic key "+Quoted(c.key)+" has no Publish: no code calls app.Publish(ctx, "+Quoted(c.key)+"), so its on:topic never runs")
		}
	}
	for _, c := range published {
		if c.known && !hasTopicKey(made, c.key) {
			hint(c, "app.Publish names the topic key "+Quoted(c.key)+", and no gx.TopicKey call makes it: no page listens to it")
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].File != out[j].File {
			return out[i].File < out[j].File
		}
		return out[i].Line < out[j].Line
	})
	return out
}

// hasTopicKey reports whether a call of the list can have the key: a call
// with the same constant key, or a call with a key that is not a constant.
func hasTopicKey(calls []topicCall, key string) bool {
	for _, c := range calls {
		if !c.known || c.key == key {
			return true
		}
	}
	return false
}

// gxFuncName returns the name of a function of package gx that fun names:
// "TopicKey" for a function, "App.Publish" for a method. It returns "" for
// every other call.
func gxFuncName(pkg *packages.Package, fun ast.Expr) string {
	var id *ast.Ident
	switch f := ast.Unparen(fun).(type) {
	case *ast.Ident:
		id = f
	case *ast.SelectorExpr:
		id = f.Sel
	default:
		return ""
	}
	fn, ok := pkg.TypesInfo.Uses[id].(*types.Func)
	if !ok || fn.Pkg() == nil || fn.Pkg().Path() != "github.com/alternayte/gx" {
		return ""
	}
	if recv := fn.Type().(*types.Signature).Recv(); recv != nil {
		t := recv.Type()
		if p, ok := t.(*types.Pointer); ok {
			t = p.Elem()
		}
		if named, ok := t.(*types.Named); ok {
			return named.Obj().Name() + "." + fn.Name()
		}
		return ""
	}
	return fn.Name()
}
