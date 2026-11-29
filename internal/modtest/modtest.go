// Package modtest writes the module files of a scratch app module that uses
// the gx of a checkout of this repository. A test that builds such a module
// needs the requirements and the sums of the modules that package gx
// imports: github.com/andybalholm/brotli (REQ-RTE-21).
package modtest

import (
	"os"
	"path/filepath"
	"strings"
)

// imported lists the modules that package gx imports.
var imported = []string{"github.com/andybalholm/brotli"}

// GoMod returns the go.mod of a module named app that uses the gx of the
// checkout at repo. It requires each module that package gx imports at the
// version of the go.mod of the checkout.
func GoMod(repo string) string {
	var b strings.Builder
	b.WriteString("module app\n\ngo 1.25.0\n\nrequire github.com/alternayte/gx v0.0.0\n")
	mod, _ := os.ReadFile(filepath.Join(repo, "go.mod"))
	for _, line := range strings.Split(string(mod), "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && contains(imported, fields[0]) {
			b.WriteString("\nrequire " + fields[0] + " " + fields[1] + " // indirect\n")
		}
	}
	b.WriteString("\nreplace github.com/alternayte/gx => " + filepath.ToSlash(repo) + "\n")
	return b.String()
}

// GoSum returns the go.sum of that module: the lines of the go.sum of the
// checkout for the modules that package gx imports.
func GoSum(repo string) string {
	sum, _ := os.ReadFile(filepath.Join(repo, "go.sum"))
	var b strings.Builder
	for _, line := range strings.Split(string(sum), "\n") {
		if fields := strings.Fields(line); len(fields) == 3 && contains(imported, fields[0]) {
			b.WriteString(line + "\n")
		}
	}
	return b.String()
}

// Write writes the go.mod and the go.sum of the module into dir.
func Write(dir, repo string) error {
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(GoMod(repo)), 0o644); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "go.sum"), []byte(GoSum(repo)), 0o644)
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// SumFor returns the go.sum for a go.mod that GoMod wrote: the sums of the
// checkout that its replace line names, or "" for a different go.mod.
func SumFor(goMod string) string {
	const marker = "replace github.com/alternayte/gx => "
	i := strings.Index(goMod, marker)
	if i < 0 {
		return ""
	}
	repo, _, _ := strings.Cut(goMod[i+len(marker):], "\n")
	return GoSum(filepath.FromSlash(strings.TrimSpace(repo)))
}
