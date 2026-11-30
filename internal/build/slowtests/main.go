// Command slowtests reads the output of `go test -json` on stdin and writes
// the run in the short form of `go test`: one line per package, and the full
// output of each test that fails, of each build that fails and of each
// package-level failure such as a panic or a timeout. After the run it lists
// the slowest tests. It exits with status 1 when a test, a package or a build
// failed, so a step that pipes `go test -json` into it still fails.
//
//	go test -json ./... | go run ./internal/build/slowtests -n 25
package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"time"
)

// event is one line of `go test -json` (see `go doc test2json`).
type event struct {
	Action     string
	Package    string
	Test       string
	Elapsed    float64
	Output     string
	ImportPath string
}

type timing struct {
	pkg, test string
	elapsed   float64
	failed    bool
}

type key struct{ pkg, test string }

func main() {
	n := flag.Int("n", 25, "the number of slowest tests to list")
	flag.Parse()
	failed, err := run(os.Stdin, os.Stdout, *n)
	if err != nil {
		fmt.Fprintln(os.Stderr, "slowtests:", err)
		os.Exit(2)
	}
	if failed {
		os.Exit(1)
	}
}

func run(in io.Reader, out io.Writer, n int) (bool, error) {
	w := bufio.NewWriter(out)
	defer w.Flush()

	// Output of a test is kept until the test ends; it is written only when
	// the test fails.
	pending := map[key]*strings.Builder{}
	// A package that runs again from the cache, or a package that the gate
	// runs twice, reports its tests twice; the slower result counts.
	times := map[key]*timing{}
	failed := false

	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	for sc.Scan() {
		line := sc.Bytes()
		var e event
		if err := json.Unmarshal(line, &e); err != nil || e.Action == "" {
			// go test writes some errors as plain text, for example a
			// package pattern that matches nothing.
			fmt.Fprintf(w, "%s\n", line)
			continue
		}
		switch e.Action {
		case "build-output":
			w.WriteString(e.Output)
			continue
		case "build-fail":
			failed = true
			fmt.Fprintf(w, "FAIL build of %s\n", e.ImportPath)
			w.Flush()
			continue
		}
		if e.Test == "" {
			// Package-level output: the "ok" and "FAIL" lines, and the
			// output of a panic or a timeout that no test owns.
			switch e.Action {
			case "output":
				if o := e.Output; o != "PASS\n" && o != "FAIL\n" && !strings.HasPrefix(o, "=== ") {
					w.WriteString(o)
					// The log of a CI step then shows each package
					// when it ends.
					w.Flush()
				}
			case "fail":
				failed = true
				w.Flush()
			}
			continue
		}
		k := key{e.Package, e.Test}
		switch e.Action {
		case "run":
			pending[k] = &strings.Builder{}
		case "output":
			b := pending[k]
			if b == nil {
				b = &strings.Builder{}
				pending[k] = b
			}
			b.WriteString(e.Output)
		case "pass", "fail", "skip":
			if e.Action == "fail" {
				failed = true
				if b := pending[k]; b != nil {
					w.WriteString(b.String())
				}
				w.Flush()
			}
			delete(pending, k)
			if e.Action == "skip" {
				continue
			}
			t := times[k]
			if t == nil {
				t = &timing{pkg: e.Package, test: e.Test}
				times[k] = t
			}
			t.elapsed = max(t.elapsed, e.Elapsed)
			t.failed = t.failed || e.Action == "fail"
		}
	}
	if err := sc.Err(); err != nil {
		return failed, err
	}
	// A test that never ended belongs to a package that panicked or timed
	// out; its output explains the failure.
	for k, b := range pending {
		if b.Len() > 0 {
			fmt.Fprintf(w, "--- output of %s %s, which did not end\n%s", k.pkg, k.test, b.String())
		}
	}

	var all []*timing
	for _, t := range times {
		// Subtests are part of their top-level test; parallel subtests
		// would count twice.
		if !strings.Contains(t.test, "/") {
			all = append(all, t)
		}
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].elapsed != all[j].elapsed {
			return all[i].elapsed > all[j].elapsed
		}
		return all[i].pkg+all[i].test < all[j].pkg+all[j].test
	})
	if len(all) > n {
		all = all[:n]
	}
	fmt.Fprintf(w, "\nslowest %d tests:\n", len(all))
	for _, t := range all {
		mark := ""
		if t.failed {
			mark = "  FAIL"
		}
		d := time.Duration(t.elapsed * float64(time.Second)).Round(10 * time.Millisecond)
		fmt.Fprintf(w, "%9s  %s %s%s\n", d, t.pkg, t.test, mark)
	}
	return failed, nil
}
