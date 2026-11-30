package compiler

import (
	"strings"
	"testing"
)

const markedButton = `package button

props {
  // gx:fuzz name-from-caller
  // Children is the label of the button.
  Children gx.Node
}

<button type="button">{p.Children}</button>
`

// TestREQ_AI_11_FuzzMarker covers the markers // gx:fuzz name-from-caller
// and // gx:fuzz context-from-caller of a props block, one on each line: the parser records it on the component and keeps it
// out of the prop description, gx fmt keeps it, the app model holds it,
// and a marker with another value or in the signals block is an error.
func TestREQ_AI_11_FuzzMarker(t *testing.T) {
	t.Parallel()
	f, diags := ParseFile("Button.gx", []byte(markedButton))
	if len(diags) > 0 {
		t.Fatalf("diagnostics = %v", diags)
	}
	if !f.FuzzNameFromCaller {
		t.Fatal("the parser did not record the marker")
	}
	if got := f.Props[0].Doc; got != "Children is the label of the button." {
		t.Errorf("Children doc = %q, want no marker", got)
	}
	if got := string(Format(f)); got != markedButton {
		t.Errorf("gx fmt changes the file:\n%s", got)
	}
	if m := describeComponent("Button", "example.com/ui/button", "Button.gx", f, false, nil); !m.NameFromCaller {
		t.Error("the app model has no nameFromCaller")
	}

	plain, _ := ParseFile("Button.gx", []byte(strings.Replace(markedButton, "  // gx:fuzz name-from-caller\n", "", 1)))
	if plain.FuzzNameFromCaller {
		t.Error("a component with no marker has the marker")
	}

	both := strings.Replace(markedButton, "  // gx:fuzz name-from-caller\n", "  // gx:fuzz name-from-caller\n  // gx:fuzz context-from-caller\n", 1)
	f, diags = ParseFile("Button.gx", []byte(both))
	if len(diags) > 0 || !f.FuzzNameFromCaller || !f.FuzzContextFromCaller {
		t.Fatalf("both markers: name %v, context %v, diagnostics %v", f.FuzzNameFromCaller, f.FuzzContextFromCaller, diags)
	}
	if got := string(Format(f)); got != both {
		t.Errorf("gx fmt changes the file with both markers:\n%s", got)
	}
	if m := describeComponent("Button", "example.com/ui/button", "Button.gx", f, false, nil); !m.NameFromCaller || !m.ContextFromCaller {
		t.Error("the app model has no contextFromCaller")
	}
	if plain.FuzzContextFromCaller {
		t.Error("a component with no context marker has the marker")
	}

	for name, src := range map[string]string{
		"another value":          strings.Replace(markedButton, "name-from-caller", "label", 1),
		"two values on one line": strings.Replace(markedButton, "name-from-caller", "name-from-caller context-from-caller", 1),
		"no space":               strings.Replace(markedButton, "gx:fuzz name-from-caller", "gx:fuzzname-from-caller", 1),
		"signals block":          "package button\n\nsignals {\n  // gx:fuzz name-from-caller\n  Open bool = false\n}\n\n<button type=\"button\">x</button>\n",
	} {
		if _, diags := ParseFile("Button.gx", []byte(src)); len(diags) == 0 || !strings.Contains(diags[0].String(), "gx:fuzz") {
			t.Errorf("%s: diagnostics = %v, want an error that names gx:fuzz", name, diags)
		}
	}
}
