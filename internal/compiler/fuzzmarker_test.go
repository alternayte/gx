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

// TestREQ_AI_11_FuzzMarker covers the marker // gx:fuzz name-from-caller
// of a props block: the parser records it on the component and keeps it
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

	for name, src := range map[string]string{
		"another value": strings.Replace(markedButton, "name-from-caller", "label", 1),
		"signals block": "package button\n\nsignals {\n  // gx:fuzz name-from-caller\n  Open bool = false\n}\n\n<button type=\"button\">x</button>\n",
	} {
		if _, diags := ParseFile("Button.gx", []byte(src)); len(diags) == 0 || !strings.Contains(diags[0].String(), "gx:fuzz") {
			t.Errorf("%s: diagnostics = %v, want an error that names gx:fuzz", name, diags)
		}
	}
}
