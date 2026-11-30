package gx_test

import (
	"testing"

	"github.com/alternayte/gx"
	"github.com/alternayte/gx/registry/input"
)

// TestREQ_AUT_09_SpreadReplacesAnAttribute checks that the render writes
// one attribute for each name: the last one wins, at the position of the
// first (issue 23). Classes and styles join.
func TestREQ_AUT_09_SpreadReplacesAnAttribute(t *testing.T) {
	t.Parallel()
	field := gx.FormField[string]{Name: "email", ID: "signin-email", Value: "a@b.c"}
	got := gx.String(input.Input(input.InputProps{Type: "email", Attrs: field.Attrs()}))
	want := `<input class="` + gx.Cx(input.Class, "") + `" id="signin-email" type="email" name="email" value="a@b.c" placeholder="" data-slot="input">` + "\n"
	if got != want {
		t.Errorf("the registry input with the attributes of a field:\n got %q\nwant %q", got, want)
	}

	for _, c := range []struct {
		name  string
		attrs gx.Attrs
		want  string
	}{
		{"a later value replaces an earlier one", gx.Attrs{{Key: "id", Value: ""}, {Key: "name", Value: "a"}, {Key: "id", Value: "x"}}, `<p id="x" name="a"></p>`},
		{"classes join in source order", gx.Attrs{{Key: "class", Value: "a"}, {Key: "role", Value: "note"}, {Key: "class", Value: "b"}}, `<p class="a b" role="note"></p>`},
		{"styles join", gx.Attrs{{Key: "style", Value: "color: red;", Kind: gx.AttrStyle}, {Key: "style", Value: "margin: 0", Kind: gx.AttrStyle}}, `<p style="color: red; margin: 0"></p>`},
		{"a false boolean removes the attribute", gx.Attrs{gx.Bool("hidden", true), {Key: "role", Value: "note"}, gx.Bool("hidden", false)}, `<p role="note"></p>`},
		{"a boolean replaces a value", gx.Attrs{{Key: "open", Value: "x"}, gx.Bool("open", true)}, `<p open></p>`},
	} {
		if got := gx.String(gx.El("p", c.attrs)); got != c.want {
			t.Errorf("%s: got %s, want %s", c.name, got, c.want)
		}
	}

}
