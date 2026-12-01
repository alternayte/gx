// Command motioncheck finds a registry class string with a transition
// utility and no motion-reduce:transition-none of the same variants. Under
// prefers-reduced-motion: reduce each registry transition ends, so gx fuzz
// and axe measure final colours.
//
// It reads every string literal of the .go files (not the generated
// *_gx.go) and of the .gx files under the given directories, and skips a
// directory named items. A string literal is one class string. A token
// such as after:transition-all needs motion-reduce:after:transition-none in
// the same string.
//
//	go run ./internal/build/motioncheck registry
package main

import (
	"fmt"
	"go/scanner"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// transition matches the utilities that set transition-property. The
// transition-behavior utilities transition-discrete and transition-normal,
// and transition-none, do not match.
var transition = regexp.MustCompile(`^transition(-all|-colors|-opacity|-transform|-shadow|-\[.+\]|-\(.+\))?$`)

// gxString matches a double-quoted or a raw string literal of a .gx file.
var gxString = regexp.MustCompile("\"(?:[^\"\\\\\\n]|\\\\.)*\"|`[^`]*`")

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: motioncheck <dir>...")
		os.Exit(2)
	}
	var found []string
	for _, root := range os.Args[1:] {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if d.Name() == "items" && path != root {
					return filepath.SkipDir
				}
				return nil
			}
			var lits []literal
			switch {
			case strings.HasSuffix(path, "_gx.go"):
				return nil
			case strings.HasSuffix(path, ".go"):
				lits, err = goLiterals(path)
			case strings.HasSuffix(path, ".gx"):
				lits, err = gxLiterals(path)
			default:
				return nil
			}
			if err != nil {
				return err
			}
			for _, l := range lits {
				for _, tok := range missing(l.text) {
					found = append(found, fmt.Sprintf("%s:%d: %s has no motion-reduce:%stransition-none in the same class string", path, l.line, tok, variants(tok)))
				}
			}
			return nil
		})
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
	}
	for _, f := range found {
		fmt.Fprintln(os.Stderr, f)
	}
	if len(found) > 0 {
		os.Exit(1)
	}
}

// literal is the value of one string literal and the line it starts on.
type literal struct {
	text string
	line int
}

func goLiterals(path string) ([]literal, error) {
	src, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	fset := token.NewFileSet()
	file := fset.AddFile(path, -1, len(src))
	var s scanner.Scanner
	var bad error
	s.Init(file, src, func(pos token.Position, msg string) {
		if bad == nil {
			bad = fmt.Errorf("%s: %s", pos, msg)
		}
	}, 0)
	var out []literal
	for {
		pos, tok, lit := s.Scan()
		if tok == token.EOF {
			break
		}
		if tok != token.STRING {
			continue
		}
		v, err := strconv.Unquote(lit)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", fset.Position(pos), err)
		}
		out = append(out, literal{v, fset.Position(pos).Line})
	}
	return out, bad
}

func gxLiterals(path string) ([]literal, error) {
	src, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var out []literal
	for _, m := range gxString.FindAllIndex(src, -1) {
		line := 1 + strings.Count(string(src[:m[0]]), "\n")
		out = append(out, literal{string(src[m[0]+1 : m[1]-1]), line})
	}
	return out, nil
}

// missing returns each transition token of a class string with no
// motion-reduce token of the same variants.
func missing(class string) []string {
	fields := strings.Fields(class)
	have := map[string]bool{}
	for _, f := range fields {
		have[strings.Trim(f, "!")] = true
	}
	var out []string
	for _, f := range fields {
		f = strings.Trim(f, "!")
		v := variants(f)
		if !transition.MatchString(f[len(v):]) || strings.Contains(v, "motion-reduce:") {
			continue
		}
		if !have["motion-reduce:"+v+"transition-none"] {
			out = append(out, f)
		}
	}
	return out
}

// variants returns the variant prefix of a token, up to and with its last
// colon outside brackets and parentheses.
func variants(tok string) string {
	depth, end := 0, 0
	for i, r := range tok {
		switch r {
		case '[', '(':
			depth++
		case ']', ')':
			depth--
		case ':':
			if depth == 0 {
				end = i + 1
			}
		}
	}
	return tok[:end]
}
