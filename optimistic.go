package gx

import (
	"strconv"
	"strings"
)

// errorHeader marks the answer of an action whose handler gave an error, and
// the answer of a form with a field error or a handler error. The answer has
// status 200, so that the toast or the patch reaches the browser
// (REQ-ACT-10). The runtime reads the header to put optimistic signals back
// (REQ-ACT-18), and an overlay with data-gx-close="success" stays open.
const errorHeader = "Gx-Error"

// KeepSignal returns the text that reads one signal of a component instance
// into an object with the shape of the signals of the page. Generated code
// gives it to Keep for each signal that an optimistic directive writes
// (REQ-ACT-18).
func KeepSignal(base string, key Key, name string) string {
	parts := scopePath(base, key)
	var b strings.Builder
	for _, part := range parts {
		b.WriteByte('{')
		b.WriteString(strconv.Quote(part))
		b.WriteByte(':')
	}
	b.WriteByte('{')
	b.WriteString(strconv.Quote(name))
	b.WriteByte(':')
	b.WriteString(SignalPath(base, key, name))
	b.WriteString(strings.Repeat("}", len(parts)+1))
	return b.String()
}

// Keep returns the statement that gives the values of signals to the Gx
// runtime before an optimistic directive changes them. The runtime puts the
// values back when the action of the element fails (REQ-ACT-18). While a
// request of the element is in flight and the element sends no second
// request (a click with no .concurrent), the statement returns: the
// directive changes no signal, as the action does not run.
func Keep(signals ...string) string {
	return "if(window.__gx&&!window.__gx.keep(el,[" + strings.Join(signals, ",") + "]))return;"
}
