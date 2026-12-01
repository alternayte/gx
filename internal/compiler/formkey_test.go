package compiler_test

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alternayte/gx/internal/compiler"
)

// revokeRoutesGo is a form route type with a key field, a page that shows
// one form of it for each row, and a form whose route type has no key.
const revokeRoutesGo = `package sessions

import "github.com/alternayte/gx"

type Revoke struct {
	gx.Route ` + "`POST /sessions/revoke`" + `
	ID   string ` + "`gx:\"key\"`" + `
	Note string
}

func (in *Revoke) Rules() gx.Rules {
	return gx.Rules{gx.Field(&in.Note, gx.Required)}
}

var revoke = gx.Form(func(c *gx.Ctx, in *Revoke) error { return nil }, RevokeView)

type SignIn struct {
	gx.Route ` + "`POST /signin`" + `
	Password string
}

func (in *SignIn) Rules() gx.Rules {
	return gx.Rules{gx.Field(&in.Password, gx.Required)}
}

var signIn = gx.Form(func(c *gx.Ctx, in *SignIn) error { return nil }, SignInView)

type ListPage struct {
	gx.Route ` + "`GET /sessions`" + `
}

var Page = gx.Page(func(c *gx.Ctx, in ListPage) (ListViewProps, error) {
	return ListViewProps{}, nil
}, ListView)

var Routes = gx.Collect(Page, revoke, signIn)
`

const revokeViewGx = `package sessions

props {
  F RevokeForm
}

<form {...p.F.Attrs()}>
  <input type="hidden" {...p.F.ID.Attrs()} />
  <label for={p.F.Note.ID}>Note</label>
  <input {...p.F.Note.Attrs()} />
  <button type="submit">Revoke</button>
</form>
`

const signInViewGx = `package sessions

props {
  F SignInForm
}

<form {...p.F.Attrs()}>
  <label for={p.F.Password.ID}>Password</label>
  <input {...p.F.Password.Attrs()} type="password" />
  <button type="submit">Sign in</button>
</form>
`

const listViewGx = `package sessions

props {
  Revokes []RevokeForm
  SignIns []SignInForm
}

<main>
  for _, f := range p.Revokes {
    <RevokeView f={f} key={f.Key} />
  }
  for i, f := range p.SignIns {
    <form {...f.Attrs()} key={i}>
      <label for={f.Password.ID}>Password</label>
      <input {...f.Password.Attrs()} type="password" />
      <input type="password" name="old" aria-label="Old password" value="secret" />
    </form>
  }
</main>
`

const revokeTestGo = `package sessions

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/alternayte/gx"
)

func TestKeyedIDs(t *testing.T) {
	a := revoke.Props(&Revoke{ID: "a.1"}).F
	if a.FormMeta.ID != "revoke-form-a_2e1" || a.Note.ID != "revoke-a_2e1-note" || a.ID.ID != "revoke-a_2e1-iD" {
		t.Fatalf("ids of key a.1 = %q %q %q", a.FormMeta.ID, a.Note.ID, a.ID.ID)
	}
	// The key encoding is injective: no key gives the ids of another
	// key, and a key holds no path separator.
	b := revoke.Props(&Revoke{ID: "a-1"}).F
	if b.FormMeta.ID != "revoke-form-a_2d1" || b.Note.ID != "revoke-a_2d1-note" {
		t.Fatalf("ids of key a-1 = %q %q", b.FormMeta.ID, b.Note.ID)
	}
	if c := revoke.Props(&Revoke{ID: "a-note"}).F; c.ID.ID == revoke.Props(&Revoke{ID: "a"}).F.Note.ID {
		t.Fatalf("key a-note and key a give one id %q", c.ID.ID)
	}
	if a.Key != "a.1" || a.KeyField != "iD" {
		t.Fatalf("key = %q, key field = %q", a.Key, a.KeyField)
	}
	empty := revoke.Props(&Revoke{}).F
	if empty.FormMeta.ID != "revoke-form" || empty.Note.ID != "revoke-note" || empty.Key != "" {
		t.Fatalf("ids with no key = %q %q %q", empty.FormMeta.ID, empty.Note.ID, empty.Key)
	}
	// A failed submit binds the same key, so the ids match.
	req := httptest.NewRequest("POST", "/sessions/revoke", strings.NewReader(url.Values{"iD": {"b"}, "note": {""}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	revoke.ServeHTTP(rec, req)
	body := rec.Body.String()
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(body, ` + "`" + `id="revoke-form-b"` + "`" + `) || !strings.Contains(body, ` + "`" + `id="revoke-b-note"` + "`" + `) {
		t.Fatalf("failed submit = %d:\n%s", rec.Code, body)
	}
	if gx.FieldID("revoke", "b") != "revoke-b" {
		t.Fatal("FieldID")
	}
}
`

func revokeTree(t *testing.T, routes string) string {
	t.Helper()
	return writeTree(t, map[string]string{
		"go.mod":                 moduleWithGx(t),
		"sessions/routes.go":     routes,
		"sessions/RevokeView.gx": revokeViewGx,
		"sessions/SignInView.gx": signInViewGx,
		"sessions/ListView.gx":   listViewGx,
		"sessions/key_test.go":   revokeTestGo,
	})
}

// TestREQ_FRM_03_KeyField checks the key field of a route type: the form id
// is <name>-form-<key>, each field id is <name>-<key>-<path>, the key in an
// injective encoding (letters and digits stay, each other byte is _ and two
// hex digits), an empty key gives the ids of before, and a failed
// submit renders the ids of the key that it binds (REQ-FRM-03).
func TestREQ_FRM_03_KeyField(t *testing.T) {
	t.Parallel()
	dir := revokeTree(t, revokeRoutesGo)
	writeGenerated(t, dir)
	cmd := exec.Command("go", "test", "./...")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go test: %v\n%s", err, out)
	}
}

// TestREQ_FRM_03_TwoKeyFields checks GX3007: a route type with two key
// fields, and a key field that is not a bound field of a basic type, fail
// at gx generate (REQ-FRM-03).
func TestREQ_FRM_03_TwoKeyFields(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, routes, want string }{
		{"two keys", strings.Replace(revokeRoutesGo, "Note string\n", "Note string `gx:\"key\"`\n", 1), `has two key fields: "ID" and "Note"`},
		{"a slice key", strings.Replace(revokeRoutesGo, "ID   string `gx:\"key\"`", "ID   []string `gx:\"key\"`", 1), `key field "ID" of "Revoke" is not a bound field of a basic type`},
	} {
		dir := revokeTree(t, c.routes)
		_, diags := compiler.Generate(dir)
		found := false
		for _, d := range diags {
			if d.Code == compiler.CodeRouteKey && strings.Contains(d.Msg, c.want) {
				found = true
			}
		}
		if !found {
			t.Errorf("%s: diagnostics = %v, want GX3007 with %q", c.name, diags, c.want)
		}
	}
}

// TestREQ_FRM_03_FormHints checks the hints of gx check: GX2023 for a form
// of a route type with no key field in a loop, also through a component,
// and none for a route type with a key field; GX2024 for an input of type
// password with a value attribute, and none for the spread of a form field,
// whose value the render drops (REQ-FRM-03).
func TestREQ_FRM_03_FormHints(t *testing.T) {
	t.Parallel()
	count := func(diags []compiler.Diagnostic, code string, line int) int {
		n := 0
		for _, d := range diags {
			if d.Code == code && d.Line == line && d.Hint && strings.HasSuffix(d.File, "ListView.gx") {
				n++
			}
		}
		return n
	}
	dir := revokeTree(t, revokeRoutesGo)
	writeGenerated(t, dir)
	diags := compiler.CheckApp(dir, compiler.CheckOptions{})
	if compiler.Failed(diags) {
		t.Fatalf("diagnostics = %v, want hints only", diags)
	}
	if count(diags, compiler.CodeFormKey, 13) != 1 || count(diags, compiler.CodeFormKey, 10) != 0 {
		t.Errorf("diagnostics = %v, want GX2023 at line 13 only", diags)
	}
	if count(diags, compiler.CodePasswordValue, 15) != 0 || count(diags, compiler.CodePasswordValue, 16) != 1 {
		t.Errorf("diagnostics = %v, want GX2024 at line 16 only", diags)
	}
	dir = revokeTree(t, strings.Replace(revokeRoutesGo, " `gx:\"key\"`", "", 1))
	writeGenerated(t, dir)
	if diags := compiler.CheckApp(dir, compiler.CheckOptions{}); count(diags, compiler.CodeFormKey, 10) != 1 {
		t.Errorf("no key: diagnostics = %v, want GX2023 at the component call of line 10", diags)
	}
}

// TestREQ_ACT_18_OptimisticForm checks optimistic:submit on an element that
// spreads the Attrs of a generated form value and has no on:submit: the
// directive compiles to a handler of gx-submit, the event that the runtime
// dispatches on the form before it sends the request (REQ-ACT-18).
func TestREQ_ACT_18_OptimisticForm(t *testing.T) {
	t.Parallel()
	view := `package sessions

props {
  F RevokeForm
}

signals {
  Halted bool = false
}

<form {...p.F.Attrs()} optimistic:submit={$Halted = true}>
  <input type="hidden" {...p.F.ID.Attrs()} />
  <button type="submit">Revoke</button>
</form>
`
	dir := writeTree(t, map[string]string{
		"go.mod":                 moduleWithGx(t),
		"sessions/routes.go":     revokeRoutesGo,
		"sessions/RevokeView.gx": view,
		"sessions/SignInView.gx": signInViewGx,
		"sessions/ListView.gx":   listViewGx,
	})
	files, diags := compiler.Generate(dir)
	if compiler.Failed(diags) {
		t.Fatalf("diagnostics = %v", diags)
	}
	src := string(files[filepath.Join(dir, "sessions/RevokeView_gx.go")])
	want := `gx.Client("data-on:gx-submit", gx.Keep(gx.KeepSignal("sessions.RevokeView", p.GxKey, "halted"))+`
	if !strings.Contains(src, want) || !strings.Contains(src, `gx.ExprOp("keep", `) {
		t.Fatalf("RevokeView_gx.go lacks %s:\n%s", want, src)
	}
	// An element with no form spread still needs an action.
	plain := strings.Replace(view, `{...p.F.Attrs()} `, ``, 1)
	dir = writeTree(t, map[string]string{
		"go.mod":                 moduleWithGx(t),
		"sessions/routes.go":     revokeRoutesGo,
		"sessions/RevokeView.gx": plain,
		"sessions/SignInView.gx": signInViewGx,
		"sessions/ListView.gx":   listViewGx,
	})
	if _, diags := compiler.Generate(dir); !hasCode(diags, compiler.CodeOptimistic) {
		t.Fatalf("diagnostics = %v, want GX4013 for a form with no form spread", diags)
	}
}
