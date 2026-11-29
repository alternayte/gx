package gx_test

import (
	"os"
	"strings"
	"testing"
)

func readRuntimeJS(t *testing.T) string {
	t.Helper()
	return readModuleJS(t, "gx")
}

// readModuleJS returns one built module of the runtime.
func readModuleJS(t *testing.T, module string) string {
	t.Helper()
	data, err := os.ReadFile("runtime/js/" + module + ".js")
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// TestREQ_STY_09_NavigationTransitionRuntime covers the runtime half of
// layout-aware view transitions: navigation runs inside
// document.startViewTransition (REQ-STY-09). Morph navigation is the nav
// module (REQ-RTE-12).
func TestREQ_STY_09_NavigationTransitionRuntime(t *testing.T) {
	js := readModuleJS(t, "nav")
	if !strings.Contains(js, "startViewTransition") {
		t.Fatal("the runtime does not start a view transition")
	}
	if !strings.Contains(js, "Gx-Nav") {
		t.Fatal("the runtime no longer performs layout-aware navigation")
	}
}

// TestREQ_STY_10_ReducedMotionRuntime covers the reduced-motion default: the
// runtime skips the transition and the injected CSS stops the transition
// animations (REQ-STY-10).
func TestREQ_STY_10_ReducedMotionRuntime(t *testing.T) {
	js := readRuntimeJS(t)
	for _, want := range []string{"prefers-reduced-motion", "animation: none"} {
		if !strings.Contains(js, want) {
			t.Fatalf("the runtime lacks %q", want)
		}
	}
}

// TestREQ_CNT_04_CopyButtonRuntime covers the copy button of highlighted
// code blocks: the runtime handles it, so a code page ships no other JS
// (REQ-CNT-04).
func TestREQ_CNT_04_CopyButtonRuntime(t *testing.T) {
	js := readRuntimeJS(t)
	if !strings.Contains(js, "data-gx-copy") {
		t.Fatal("the runtime has no copy button handler")
	}
}
