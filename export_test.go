package gx

import "time"

// ElementByID gives the tests of the package the lookup that a form
// re-render uses (REQ-FRM-05).
func ElementByID(n Node, id string) Node { return findElementByID(n, id) }

// RoomTokenAt gives the tests a token of a room with a given expiry
// (SI-17).
func RoomTokenAt(base, key string, expiry time.Time) Room {
	return Room(roomTokenAt(base, key, expiry.Unix()))
}

// TopicTokenAt gives the tests a token of a topic with a given expiry
// (SI-17).
func TopicTokenAt(key string, expiry time.Time) string {
	return topicTokenAt(key, expiry.Unix())
}

// SetTopicWait sets the wait of a topic stream from the first message to
// its events, and returns the function that puts the old wait back
// (REQ-ACT-22).
func SetTopicWait(d time.Duration) func() {
	old := topicWait
	topicWait = d
	return func() { topicWait = old }
}

// HoldTopicWait makes the wait of each topic stream end only when the test
// sends on the channel that the wait gives to waits, with the length of the
// wait. It returns the function that puts time.After back (REQ-ACT-22).
func HoldTopicWait() (waits <-chan TopicWaitEnd, restore func()) {
	ch := make(chan TopicWaitEnd, 64)
	old := topicAfter
	topicAfter = func(d time.Duration) <-chan time.Time {
		end := make(chan time.Time, 1)
		ch <- TopicWaitEnd{Wait: d, End: end}
		return end
	}
	return ch, func() { topicAfter = old }
}

// TopicWaitEnd is one wait of a topic stream: its length and the channel
// that ends it.
type TopicWaitEnd struct {
	Wait time.Duration
	End  chan<- time.Time
}

// TopicStreams gives the tests the number of streams of this replica that
// joined the topic key (REQ-ACT-22).
func (a *App) TopicStreams(key string) int {
	a.topics.mu.Lock()
	defer a.topics.mu.Unlock()
	if t := a.topics.topics[key]; t != nil {
		return len(t.streams)
	}
	return 0
}

// SetTopicBeat sets the time between two comments of an idle topic stream,
// and returns the function that puts the old time back (REQ-ACT-22).
func SetTopicBeat(d time.Duration) func() {
	old := topicBeat
	topicBeat = d
	return func() { topicBeat = old }
}

// RuntimeURL gives the tests the URL of a runtime file below the hash of
// the runtime set of the app (REQ-RTE-21).
func (a *App) RuntimeURL(name string) string { return a.runtimeURL(name) }

// AppStylesheetURL gives the tests the URL of the app stylesheet, with the
// hash of its content (REQ-STY-13).
func AppStylesheetURL() string { return stylesheetURL("") }

// ModuleMarkers gives the tests the markers of each behaviour module, by
// the name of its file (REQ-REG-07).
func ModuleMarkers() map[string][]string {
	return map[string][]string{
		"behavior": moduleMarkers.behavior,
		"tabs":     moduleMarkers.tabs,
		"toast":    moduleMarkers.toast,
		"overlay":  moduleMarkers.overlay,
	}
}
