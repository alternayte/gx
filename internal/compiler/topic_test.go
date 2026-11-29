package compiler_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/alternayte/gx/internal/compiler"
)

const topicRoutes = "package route\n\nimport \"github.com/alternayte/gx\"\n\ntype Fresh struct {\n\tgx.Route `POST /orders/fresh`\n}\n"

const topicActions = "package orders\n\nimport (\n\t\"app/orders/route\"\n\n\t\"github.com/alternayte/gx\"\n)\n\nvar fresh = gx.Action(func(c *gx.Ctx, in route.Fresh) error { return nil })\n\nvar Routes = gx.Collect(fresh)\n"

// topicView returns a component with a prop of the type typ and the body.
func topicView(typ, body string) string {
	return "package orders\n\nimport \"app/orders/route\"\n\nprops {\n  Orders " + typ + "\n  Name string\n}\n\n" + body + "\n"
}

// TestREQ_ACT_22_TopicCodegen checks the generated code of on:topic: the
// action call of the event topic, with the token of the topic on the element.
// The code is the same under each adapter (REQ-ACT-22, REQ-ACT-09).
func TestREQ_ACT_22_TopicCodegen(t *testing.T) {
	for _, adapter := range []string{"datastar", "htmx"} {
		t.Run(adapter, func(t *testing.T) {
			dir := writeTree(t, map[string]string{
				"go.mod":                moduleWithGx(t),
				"gx.toml":               "adapter = \"" + adapter + "\"\n",
				"orders/route/route.go": topicRoutes,
				"orders/actions.go":     topicActions,
				"orders/List.gx":        topicView("gx.Topic", `<ul id="orders" on:topic(p.Orders)={route.Fresh{}}><li>{p.Name}</li></ul>`),
			})
			src := string(generateFiles(t, dir)[filepath.Join(dir, "orders/List_gx.go")])
			for _, want := range []string{
				`gx.On("topic", "POST", (route.Fresh{}).URL(), "")`,
				`gx.Attr{Key: "data-gx-topic", Value: gx.TopicToken(p.Orders), Kind: gx.AttrText}`,
			} {
				if !strings.Contains(src, want) {
					t.Errorf("List_gx.go lacks %s", want)
				}
			}
			if t.Failed() {
				t.Logf("List_gx.go:\n%s", src)
			}
		})
	}
}

// TestREQ_ACT_22_TopicNeedsATopic checks GX4015: the argument of on:topic
// is a gx.Topic, its handler is one action, and an element listens to one
// topic. A modifier of on:topic is GX4010 (REQ-ACT-22).
func TestREQ_ACT_22_TopicNeedsATopic(t *testing.T) {
	cases := []struct {
		name, typ, body, code, msg string
	}{
		{"string", "string", `<ul on:topic(p.Orders)={route.Fresh{}}></ul>`, compiler.CodeTopic, "it has the type string"},
		{"undefined", "gx.Topic", `<ul on:topic(p.Missing)={route.Fresh{}}></ul>`, compiler.CodeType, "Missing"},
		{"room", "gx.Room", `<ul on:topic(p.Orders)={route.Fresh{}}></ul>`, compiler.CodeTopic, "gx.Room"},
		{"no action", "gx.Topic", "signals {\n  N int = 0\n}\n\n<ul on:topic(p.Orders)={$N++}></ul>", compiler.CodeTopic, "not an action"},
		{"two topics", "gx.Topic", `<ul on:topic(p.Orders)={route.Fresh{}} on:topic(p.Orders)={route.Fresh{}}></ul>`, compiler.CodeTopic, "one topic"},
		{"modifier", "gx.Topic", `<ul on:topic(p.Orders).debounce(1s)={route.Fresh{}}></ul>`, compiler.CodeEventMod, "no modifier"},
		{"no argument", "gx.Topic", `<ul on:topic={route.Fresh{}}></ul>`, compiler.CodeEventMod, "needs a topic"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := writeTree(t, map[string]string{
				"go.mod":                moduleWithGx(t),
				"orders/route/route.go": topicRoutes,
				"orders/actions.go":     topicActions,
				"orders/List.gx":        topicView(c.typ, c.body),
			})
			_, diags := compiler.Generate(dir)
			got := codesOf(diags, c.code)
			if len(got) != 1 || len(diags) != 1 || !strings.Contains(got[0].Msg, c.msg) || !strings.HasSuffix(got[0].File, "List.gx") || got[0].Line < 10 {
				t.Fatalf("diagnostics = %v, want one %s with %q", diags, c.code, c.msg)
			}
			if c.code == compiler.CodeTopic && c.typ != "gx.Topic" && got[0].Col != 14 {
				t.Errorf("the diagnostic is at column %d, want the argument at column 14", got[0].Col)
			}
		})
	}
}

// TestREQ_ACT_17_TopicKeyWithNoPublishIsAHint checks the hint GX4016: a
// constant key of gx.TopicKey with no Publish of the key, and a constant key
// of Publish that no gx.TopicKey makes. A key that is not a constant gives
// no hint, and a hint does not fail the check (REQ-ACT-17, REQ-ACT-22).
func TestREQ_ACT_17_TopicKeyWithNoPublishIsAHint(t *testing.T) {
	src := `package orders

import (
	"context"

	"github.com/alternayte/gx"
)

const shared = "board"

func Load(c *gx.Ctx, user string) ListProps {
	_ = gx.TopicKey(c, "stock")
	_ = gx.TopicKey(c, shared)
	return ListProps{Orders: gx.TopicKey(c, "orders")}
}

func Work(ctx context.Context, app *gx.App) {
	_ = app.Publish(ctx, "orders")
	_ = app.Publish(ctx, shared)
	_ = app.Publish(ctx, "prices")
}
`
	files := map[string]string{
		"go.mod":                moduleWithGx(t),
		"orders/route/route.go": topicRoutes,
		"orders/List.gx":        topicView("gx.Topic", `<ul id="orders" on:topic(p.Orders)={route.Fresh{}}><li>{p.Name}</li></ul>`),
		"orders/orders.go":      src,
		"orders/actions.go":     topicActions,
		"main.go":               "package main\n\nimport (\n\t\"app/orders\"\n\n\t\"github.com/alternayte/gx\"\n)\n\nfunc main() {\n\tgx.New(gx.Config{}).Group(\"/\", orders.Routes)\n}\n",
	}
	dir := writeTree(t, files)
	writeGenerated(t, dir)
	diags := compiler.CheckApp(dir, compiler.CheckOptions{})
	got := codesOf(diags, compiler.CodeTopicKey)
	if len(got) != 2 || len(diags) != 2 {
		t.Fatalf("diagnostics = %v, want two hints GX4016", diags)
	}
	if !got[0].Hint || got[0].Line != 12 || !strings.Contains(got[0].Msg, `"stock"`) || !strings.Contains(got[0].Msg, "no Publish") {
		t.Errorf("first hint = %+v, want the TopicKey of \"stock\" at orders.go:12", got[0])
	}
	if !got[1].Hint || got[1].Line != 20 || !strings.Contains(got[1].Msg, `"prices"`) {
		t.Errorf("second hint = %+v, want the Publish of \"prices\" at orders.go:20", got[1])
	}
	if compiler.Failed(diags) {
		t.Error("a hint fails the check")
	}

	// A key that is not a constant can be each key: no hint.
	files["orders/orders.go"] = strings.Replace(src, `_ = app.Publish(ctx, "prices")`, `_ = app.Publish(ctx, "orders:"+ctx.Value("user").(string))`, 1)
	dir = writeTree(t, files)
	writeGenerated(t, dir)
	if diags := compiler.CheckApp(dir, compiler.CheckOptions{}); len(diags) != 0 {
		t.Errorf("with a Publish of a key that is not a constant: diagnostics = %v, want none", diags)
	}
}
