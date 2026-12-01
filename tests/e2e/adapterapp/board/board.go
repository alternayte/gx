// Package board is the one slice of the adapter contract app: one action
// for each answer kind, each event modifier, a form and two pages in one
// layout. It has no signals.
package board

import (
	"errors"
	"strconv"
	"sync"
	"time"

	"adapterapp/board/route"

	"github.com/alternayte/gx"
	"github.com/alternayte/gx/registry/button"
	"github.com/alternayte/gx/registry/tabs"
)

// state is the server state of the app. The suite runs one browser page at
// a time.
var state = struct {
	sync.Mutex
	inc, last, first, tick int
	counts                 map[string]int
}{counts: map[string]int{}}

// A patch names its target by the id of its root element, so each patched
// node is one element with a fixed id.

// value is a number with an id.
func value(id string, n int) gx.Node {
	return gx.El("output", gx.Attrs{{Key: "id", Value: id}}, gx.Text(strconv.Itoa(n)))
}

// item is the node of the append and the prepend patches. The adapter puts
// it inside the element with the same id.
func item(label string) gx.Node {
	return gx.El("div", gx.Attrs{{Key: "id", Value: "items"}}, gx.Text(label))
}

func swapped(label string) gx.Node {
	return gx.El("p", gx.Attrs{{Key: "id", Value: "swap"}}, gx.Text(label))
}

func gone() gx.Node {
	return gx.El("p", gx.Attrs{{Key: "id", Value: "gone"}}, gx.Text("here"))
}

// flag is the value that the layout loader reads (issue 36). The suite
// changes it with a request outside the app.
var flag = struct {
	sync.Mutex
	value string
}{value: "on"}

// SetFlag changes the value that the layout shows.
func SetFlag(v string) {
	flag.Lock()
	flag.value = v
	flag.Unlock()
}

// Layout wraps each page in the shell. Its loader reads the flag.
var Layout = gx.Layout(func(c *gx.Ctx) (string, error) {
	flag.Lock()
	defer flag.Unlock()
	return flag.value, nil
}, func(f string, children gx.Node) gx.Node {
	return Shell(ShellProps{Flag: f, Children: children})
})

// PlainLayout is a different root layout (issue 29).
var PlainLayout = gx.Layout(nil, func(_ struct{}, children gx.Node) gx.Node {
	return gx.El("div", gx.Attrs{{Key: "id", Value: "plain-layout"}}, children)
})

// NotFound is the 404 component of the app.
func NotFound(*gx.Ctx) gx.Node {
	return gx.El("h1", gx.Attrs{{Key: "id", Value: "not-found"}}, gx.Text("Not found"))
}

// ServerError is the 500 component of the app.
func ServerError(*gx.Ctx) gx.Node {
	return gx.El("h1", gx.Attrs{{Key: "id", Value: "server-error"}}, gx.Text("Server error"))
}

var itemsPage = gx.Page(func(c *gx.Ctx, in route.Items) (ItemsViewProps, error) {
	return ItemsViewProps{Page: in.Page}, nil
}, ItemsView)

// itemsLoad shows the page that it loaded and counts its calls.
var itemsLoad = gx.Action(func(c *gx.Ctx, in route.ItemsLoad) error {
	state.Lock()
	state.counts["items-load"]++
	state.Unlock()
	return c.Patch(value("items-loaded", in.Page))
})

// crashPage counts the runs of its loader and panics.
var crashPage = gx.Page(func(c *gx.Ctx, in route.Crash) (struct{}, error) {
	state.Lock()
	state.counts["crash"]++
	state.Unlock()
	panic("crash")
}, func(struct{}) gx.Node { return gx.Text("never") })

// slowProps are the props of the slow page: its note is a deferred value.
type slowProps struct{ Note gx.Deferred[string] }

// slowPage takes 1 s to load, and its note takes 1.5 s more. A morph
// navigation shows the pending view, then the page with the fallback of
// the note, then the note (issue 44).
var slowPage = gx.Page(func(c *gx.Ctx, in route.Slow) (slowProps, error) {
	time.Sleep(time.Second)
	return slowProps{Note: gx.Defer(func(c *gx.Ctx) (string, error) {
		select {
		case <-time.After(1500 * time.Millisecond):
			return "Ready", nil
		case <-c.R.Context().Done():
			return "", c.R.Context().Err()
		}
	})}, nil
}, func(p slowProps) gx.Node {
	return gx.Frag(gx.El("h1", gx.Attrs{{Key: "id", Value: "slow"}}, gx.Text("Slow")),
		gx.Await(p.Note, gx.El("span", gx.Attrs{{Key: "id", Value: "note-wait"}}, gx.Text("Loading the note")),
			func(s string) gx.Node { return gx.El("span", gx.Attrs{{Key: "id", Value: "note"}}, gx.Text(s)) }))
}).Pending(func(route.Slow) gx.Node {
	return gx.El("p", gx.Attrs{{Key: "id", Value: "slow-pending"}}, gx.Text("Loading"))
})

// Count is the number of calls of a counted handler.
func Count(name string) int {
	state.Lock()
	defer state.Unlock()
	return state.counts[name]
}

var noStorePage = gx.Page(func(c *gx.Ctx, in route.NoStore) (struct{}, error) {
	c.W.Header().Set("Cache-Control", "no-store")
	return struct{}{}, nil
}, func(struct{}) gx.Node {
	return gx.El("h1", gx.Attrs{{Key: "id", Value: "nostore"}}, gx.Text("No store"))
})

var gonePage = gx.Page(func(c *gx.Ctx, in route.Gone) (struct{}, error) {
	return struct{}{}, gx.NotFound()
}, func(struct{}) gx.Node { return gx.Text("never") })

// PlainRoutes are the pages of the plain layout.
var PlainRoutes = gx.Collect(gx.Page(func(c *gx.Ctx, in route.Plain) (struct{}, error) {
	return struct{}{}, nil
}, func(struct{}) gx.Node {
	return gx.El("h1", gx.Attrs{{Key: "id", Value: "plain"}}, gx.Text("Plain"))
}), gx.Page(func(c *gx.Ctx, in route.PlainBoom) (BoomViewProps, error) {
	return boom.Props(&route.Boom{}), nil
}, BoomView))

var homePage = gx.Page(func(c *gx.Ctx, in route.Home) (HomeProps, error) {
	state.Lock()
	defer state.Unlock()
	return HomeProps{Inc: state.inc}, nil
}, Home)

var aboutPage = gx.Page(func(c *gx.Ctx, in route.About) (AboutProps, error) {
	return AboutProps{}, nil
}, About)

var inc = gx.Action(func(c *gx.Ctx, in route.Inc) error {
	state.Lock()
	state.inc++
	n := state.inc
	state.Unlock()
	return c.Patch(value("inc-value", n))
})

var addLast = gx.Action(func(c *gx.Ctx, in route.AddLast) error {
	state.Lock()
	state.last++
	n := state.last
	state.Unlock()
	return c.Patch(gx.Append, item("last "+strconv.Itoa(n)))
})

var addFirst = gx.Action(func(c *gx.Ctx, in route.AddFirst) error {
	state.Lock()
	state.first++
	n := state.first
	state.Unlock()
	return c.Patch(gx.Prepend, item("first "+strconv.Itoa(n)))
})

var swap = gx.Action(func(c *gx.Ctx, in route.Swap) error {
	return c.Patch(gx.Replace, swapped("new"))
})

var drop = gx.Action(func(c *gx.Ctx, in route.Drop) error {
	return c.Patch(gx.Remove, gone())
})

var leave = gx.Action(func(c *gx.Ctx, in route.Leave) error {
	return c.Redirect(route.About{})
})

// ChangedDetail is the detail of the event of the board.
type ChangedDetail struct {
	Count int    `json:"count"`
	Note  string `json:"note"`
}

// Changed is the domain event of the board (REQ-ISL-17). The note has the
// signs that an adapter reads in its own text.
var Changed = gx.Event[ChangedDetail]("board-changed")

var emit = gx.Action(func(c *gx.Ctx, in route.Emit) error {
	c.Emit(Changed(ChangedDetail{Count: 3, Note: "$qty @post('/x') wörld <b>"}))
	return nil
})

var notify = gx.Action(func(c *gx.Ctx, in route.Notify) error {
	return c.Toast("Saved", gx.ToastSuccess)
})

var fail = gx.Action(func(c *gx.Ctx, in route.Fail) error {
	return errors.New("the board is full")
})

var quiet = gx.Action(func(c *gx.Ctx, in route.Quiet) error { return nil })

var fade = gx.Action(func(c *gx.Ctx, in route.Fade) error {
	return c.Patch(gx.ViewTransition, value("fade-value", 1))
})

var lazy = gx.Action(func(c *gx.Ctx, in route.Lazy) error {
	return c.Patch(value("lazy-value", 1))
})

var seen = gx.Action(func(c *gx.Ctx, in route.Seen) error {
	return c.Patch(value("seen-value", 1))
})

var tick = gx.Action(func(c *gx.Ctx, in route.Tick) error {
	state.Lock()
	state.tick++
	n := state.tick
	state.Unlock()
	return c.Patch(value("tick-value", n))
})

var count = gx.Action(func(c *gx.Ctx, in route.Count) error {
	state.Lock()
	state.counts[in.Name]++
	n := state.counts[in.Name]
	state.Unlock()
	return c.Patch(value(in.Name+"-value", n))
})

var joinPage = gx.Page(func(c *gx.Ctx, in route.JoinPage) (JoinViewProps, error) {
	return join.Props(&route.Join{}), nil
}, JoinView)

var join = gx.Form(func(c *gx.Ctx, in *route.Join) error {
	if in.Name == "taken" {
		return gx.FieldError(&in.Name, "name.taken")
	}
	// The toast shows on the page of the redirect (REQ-ACT-01).
	c.Toast("Joined", gx.ToastSuccess)
	return c.Redirect(route.About{})
}, JoinView)

var signInPage = gx.Page(func(c *gx.Ctx, in route.SignIn) (SignInProps, error) {
	return SignInProps{}, nil
}, SignIn)

var haltPage = gx.Page(func(c *gx.Ctx, in route.HaltPage) (HaltViewProps, error) {
	props := halt.Props(&route.Halt{})
	state.Lock()
	defer state.Unlock()
	props.Halts, props.Stops, props.Shuts, props.Inc = state.counts["halts"], state.counts["stops"], state.counts["shuts"], state.inc
	return props, nil
}, HaltView)

// halt counts the valid submits of the confirm dialog and shows the email
// that the form sent (issue 23, issue 24).
var halt = gx.Form(func(c *gx.Ctx, in *route.Halt) error {
	state.Lock()
	state.counts["halts"]++
	n := state.counts["halts"]
	state.Unlock()
	return c.Patch(value("halts", n), gx.El("output", gx.Attrs{{Key: "id", Value: "halt-email"}}, gx.Text(in.Email)))
}, HaltView)

var stop = gx.Action(func(c *gx.Ctx, in route.Stop) error {
	state.Lock()
	state.counts["stops"]++
	n := state.counts["stops"]
	state.Unlock()
	return c.Patch(value("stops", n))
})

var shut = gx.Action(func(c *gx.Ctx, in route.Shut) error {
	state.Lock()
	state.counts["shuts"]++
	n := state.counts["shuts"]
	state.Unlock()
	return c.Patch(HaltControl(HaltControlProps{Shuts: n}))
})

// Routes lists every page, action and form of the slice.
var Routes = gx.Collect(homePage, aboutPage, inc, addLast, addFirst, swap, drop, leave, notify, emit, fail, quiet,
	fade, lazy, seen, tick, count, joinPage, join, signInPage, ordersPage, freshOrders, haltPage, halt, stop, shut,
	sessionsPage, revoke, opPage, op, loginPage, login, boomPage, boom, panesPage, pollPage, poll, slowPoll,
	noStorePage, gonePage, itemsPage, itemsLoad, crashPage, slowPage)

var sessionsPage = gx.Page(func(c *gx.Ctx, in route.Sessions) (SessionsViewProps, error) {
	var props SessionsViewProps
	for _, id := range []string{"a", "b", "c"} {
		props.Rows = append(props.Rows, revoke.Props(&route.Revoke{ID: id}).F)
	}
	return props, nil
}, SessionsView)

// revoke counts the revokes of each row (issue 21).
var revoke = gx.Form(func(c *gx.Ctx, in *route.Revoke) error {
	state.Lock()
	state.counts["revoke-"+in.ID]++
	state.Unlock()
	return nil
}, RevokeRow)

var opPage = gx.Page(func(c *gx.Ctx, in route.OpPage) (OpViewProps, error) {
	props := op.Props(&route.Op{})
	props.Got = in.Got
	return props, nil
}, OpView)

// op answers with the name of the button that submitted the form (issue
// 22).
var op = gx.Form(func(c *gx.Ctx, in *route.Op) error {
	return c.Redirect(route.OpPage{Got: in.Op})
}, OpView)

var loginPage = gx.Page(func(c *gx.Ctx, in route.LoginPage) (LoginViewProps, error) {
	return login.Props(&route.Login{}), nil
}, LoginView)

// login takes the code 1234 only, so a wrong code renders the form again
// (issue 25).
var login = gx.Form(func(c *gx.Ctx, in *route.Login) error {
	if in.Code != "1234" {
		return gx.FieldError(&in.Code, "code.wrong")
	}
	return c.Redirect(route.About{})
}, LoginView)

var boomPage = gx.Page(func(c *gx.Ctx, in route.BoomPage) (BoomViewProps, error) {
	return boom.Props(&route.Boom{}), nil
}, BoomView)

// boom counts its calls and panics (issue 30).
var boom = gx.Form(func(c *gx.Ctx, in *route.Boom) error {
	state.Lock()
	state.counts["boom"]++
	state.Unlock()
	panic("boom")
}, BoomView)

// Booms is the number of calls of the form whose handler panics.
func Booms() int {
	state.Lock()
	defer state.Unlock()
	return state.counts["boom"]
}

// orders holds the value of each topic key and the number of runs of the
// action of a page that listens to it (REQ-ACT-22).
var orders = struct {
	sync.Mutex
	value, runs map[string]int
}{value: map[string]int{}, runs: map[string]int{}}

// Bump adds one to the value of the key. The publish endpoint of the app
// calls it before it publishes the key.
func Bump(key string) {
	orders.Lock()
	orders.value[key]++
	orders.Unlock()
}

var ordersPage = gx.Page(func(c *gx.Ctx, in route.Orders) (OrdersProps, error) {
	orders.Lock()
	defer orders.Unlock()
	return OrdersProps{Key: in.Key, Topic: gx.TopicKey(c, in.Key), Value: orders.value[in.Key], Runs: orders.runs[in.Key]}, nil
}, Orders)

var freshOrders = gx.Action(func(c *gx.Ctx, in route.FreshOrders) error {
	orders.Lock()
	orders.runs[in.Key]++
	v, runs := orders.value[in.Key], orders.runs[in.Key]
	orders.Unlock()
	return c.Patch(value("orders-value", v), value("orders-runs", runs))
})

// trigger is the registry button that opens a dialog.
func trigger(id, label string) gx.Node {
	return button.Button(button.ButtonProps{Attrs: gx.Attrs{{Key: "id", Value: id}}, Children: gx.Text(label)})
}

// shutConfirm is the confirm button of the dialog that the action patches.
// It has no data-gx-close: the patch closes the dialog.
func shutConfirm() gx.Node {
	return gx.El("button", gx.Attrs{{Key: "id", Value: "shut-confirm"}, {Key: "type", Value: "button"}, gx.On("click", "POST", route.Shut{}.URL(), "")}, gx.Text("Shut"))
}

var panesPage = gx.Page(func(c *gx.Ctx, in route.Panes) (PanesViewProps, error) {
	return PanesViewProps{}, nil
}, PanesView)

// panes is the registry tab set of the panes page.
func panes() gx.Node {
	return tabs.Tabs(tabs.TabsProps{Default: "One", Children: gx.Frag(
		tabs.TabsList(tabs.TabsListProps{Label: "Panes", Children: gx.Frag(
			tabs.TabsTrigger(tabs.TabsTriggerProps{Label: "One"}),
			tabs.TabsTrigger(tabs.TabsTriggerProps{Label: "Two"}),
		)}),
		tabs.TabsContent(tabs.TabsContentProps{Label: "One", Children: gx.Text("The first pane.")}),
		tabs.TabsContent(tabs.TabsContentProps{Label: "Two", Children: gx.Text("The second pane.")}),
	)})
}

var polls = struct {
	sync.Mutex
	runs, slow int
}{}

var pollPage = gx.Page(func(c *gx.Ctx, in route.PollPage) (PollViewProps, error) {
	polls.Lock()
	defer polls.Unlock()
	return PollViewProps{Runs: polls.runs}, nil
}, PollView)

// poll gives c.Update the part with one more run: only the runs fragment
// changes.
var poll = gx.Action(func(c *gx.Ctx, in route.Poll) error {
	polls.Lock()
	polls.runs++
	n := polls.runs
	polls.Unlock()
	return c.Update(PollPart(PollPartProps{Runs: n}))
})

// slowPoll answers after 500 ms, more than its period of 200 ms.
var slowPoll = gx.Action(func(c *gx.Ctx, in route.SlowPoll) error {
	time.Sleep(500 * time.Millisecond)
	polls.Lock()
	polls.slow++
	n := polls.slow
	polls.Unlock()
	return c.Patch(value("slow-runs", n))
})
