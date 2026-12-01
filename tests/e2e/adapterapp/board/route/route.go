// Package route holds the route types of the board slice (DR-01).
package route

import "github.com/alternayte/gx"

// Home is the page with one control for each action answer.
type Home struct {
	gx.Route `GET /{$}`
}

// About is the second page of the layout.
type About struct {
	gx.Route `GET /about`
}

// NoStore is a page whose answer is Cache-Control: no-store: the runtime
// keeps no copy of it for Back (issue 28).
type NoStore struct {
	gx.Route `GET /nostore`
}

// Gone is a page whose loader answers 404 (issue 29).
type Gone struct {
	gx.Route `GET /gone`
}

// Items is a page of a list: its on:load action loads the rows of the
// page in the query (D-370).
type Items struct {
	gx.Route `GET /items`
	Page     int `query:"page"`
}

// ItemsLoad is the on:load action of Items.
type ItemsLoad struct {
	gx.Route `GET /items/load`
	Page     int `query:"page"`
}

// Slow is a page whose loader takes 1 s: it has a pending view and a
// deferred section (issue 44).
type Slow struct {
	gx.Route `GET /slow`
}

// Crash is a page whose loader panics (D-370).
type Crash struct {
	gx.Route `GET /crash`
}

// PlainBoom is the form whose handler panics, in the plain layout with no
// toaster (D-370).
type PlainBoom struct {
	gx.Route `GET /plain/boom`
}

// Plain is a page in a different root layout (issue 29).
type Plain struct {
	gx.Route `GET /plain`
}

// Inc answers with a morph patch.
type Inc struct {
	gx.Route `POST /inc`
}

// AddLast answers with an append patch.
type AddLast struct {
	gx.Route `POST /items/last`
}

// AddFirst answers with a prepend patch.
type AddFirst struct {
	gx.Route `POST /items/first`
}

// Swap answers with a replace patch.
type Swap struct {
	gx.Route `PUT /swap`
}

// Drop answers with a remove patch.
type Drop struct {
	gx.Route `DELETE /drop`
}

// Leave answers with a redirect.
type Leave struct {
	gx.Route `POST /leave`
}

// Emit answers with a domain event.
type Emit struct {
	gx.Route `POST /emit`
}

// Notify answers with a toast.
type Notify struct {
	gx.Route `POST /notify`
}

// Fail answers with an error.
type Fail struct {
	gx.Route `POST /fail`
}

// Quiet answers with nothing.
type Quiet struct {
	gx.Route `POST /quiet`
}

// Fade answers with a patch inside a view transition.
type Fade struct {
	gx.Route `PATCH /fade`
}

// Lazy runs on load.
type Lazy struct {
	gx.Route `GET /lazy`
}

// Seen runs when its element is visible.
type Seen struct {
	gx.Route `GET /seen`
}

// Tick runs on an interval.
type Tick struct {
	gx.Route `GET /tick`
}

// Count adds one to the counter with the name. The page invokes it with
// each event modifier.
type Count struct {
	gx.Route `POST /count/{name}`
	Name     string
}

// JoinPage is the page of the form.
type JoinPage struct {
	gx.Route `GET /join`
}

// Join is the form input.
type Join struct {
	gx.Route `POST /join`
	Name     string
}

// Rules declares the rules of the form.
func (in *Join) Rules() gx.Rules {
	return gx.Rules{gx.Field(&in.Name, gx.Required, gx.MinLen(3))}
}

// SignIn is the page that the middleware of a signed-out viewer sends a
// write to.
type SignIn struct {
	gx.Route `GET /signin`
}

// Orders is the page that listens to the server topic of its key
// (REQ-ACT-22).
type Orders struct {
	gx.Route `GET /orders/{key}`
	Key      string
}

// FreshOrders runs when server code publishes the key of the page.
type FreshOrders struct {
	gx.Route `POST /orders/{key}/fresh`
	Key      string
}

// HaltPage is the page of the confirm dialogs (issue 24).
type HaltPage struct {
	gx.Route `GET /halt`
}

// Halt is the form of the confirm dialog. Its field joins the registry
// input through a spread (issue 23).
type Halt struct {
	gx.Route `POST /halt`
	Email    string
}

// Rules declares the rules of the form.
func (in *Halt) Rules() gx.Rules {
	return gx.Rules{gx.Field(&in.Email, gx.Required, gx.Email)}
}

// Stop is the on: action of a confirm button that closes its dialog on
// success.
type Stop struct {
	gx.Route `POST /stop`
}

// Shut answers with a patch of the element that holds an open dialog, with
// the dialog closed.
type Shut struct {
	gx.Route `POST /shut`
}

// Sessions is the page with one revoke form for each row (issue 21).
type Sessions struct {
	gx.Route `GET /sessions`
}

// Revoke is the form of one row. Its key field gives each form its own
// ids, and a failed submit patches the form of its row.
type Revoke struct {
	gx.Route `POST /sessions/revoke`
	ID       string `gx:"key"`
	Code     string
}

// Rules declares the rules of the form.
func (in *Revoke) Rules() gx.Rules {
	return gx.Rules{gx.Field(&in.Code, gx.Required)}
}

// OpPage is the page of the form with two submit buttons (issue 22). Got is
// the button that the last submit sent.
type OpPage struct {
	gx.Route `GET /op`
	Got      string `query:"got"`
}

// Op is the form with two submit buttons of one name.
type Op struct {
	gx.Route `POST /op`
	Op       string
}

// Rules declares the rules of the form.
func (in *Op) Rules() gx.Rules {
	return gx.Rules{gx.Field(&in.Op, gx.OneOf("save", "delete"))}
}

// LoginPage is the page of the sign-in form (issue 25).
type LoginPage struct {
	gx.Route `GET /login`
}

// Login is a sign-in form with a password and a code.
type Login struct {
	gx.Route `POST /login`
	Password string
	Code     string
}

// Rules declares the rules of the form.
func (in *Login) Rules() gx.Rules {
	return gx.Rules{gx.Field(&in.Password, gx.Required)}
}

// BoomPage is the page of the form whose handler panics (issue 30).
type BoomPage struct {
	gx.Route `GET /boom`
}

// Boom is the form whose handler panics.
type Boom struct {
	gx.Route `POST /boom`
	Note     string
}

// Rules declares the rules of the form.
func (in *Boom) Rules() gx.Rules {
	return gx.Rules{gx.Field(&in.Note, gx.MaxLen(20))}
}

// Panes is the page of the tabs and a dialog trigger (issue 32).
type Panes struct {
	gx.Route `GET /panes`
}

// PollPage is the page of the polls (issue 35).
type PollPage struct {
	gx.Route `GET /poll`
}

// Poll runs on the interval of the part of the poll page and calls
// c.Update.
type Poll struct {
	gx.Route `GET /poll/fresh`
}

// SlowPoll runs on an interval that is shorter than its handler.
type SlowPoll struct {
	gx.Route `GET /poll/slow`
}
