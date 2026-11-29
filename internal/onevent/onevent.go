// Package onevent holds the facts of an on: event that package gx and the
// compiler share (REQ-ACT-08).
package onevent

import "strings"

// Concurrent is the modifier that lets an element send a request while an
// earlier request of the element is in flight.
const Concurrent = "concurrent"

// Topic is the event of a server topic: on:topic(t) runs its action when
// server code publishes the key of t (REQ-ACT-22).
const Topic = "topic"

// Background reports whether the event is one that no user makes: the
// element of such an event gets no pending mark and no guard. The event can
// carry its period, as in "interval(5s)".
func Background(event string) bool {
	name, _, _ := strings.Cut(event, "(")
	switch name {
	case "load", "visible", "interval", Topic:
		return true
	}
	return false
}
