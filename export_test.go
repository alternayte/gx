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

// RuntimeURL gives the tests the URL of a runtime file below the hash of
// the runtime set of the app (REQ-RTE-21).
func (a *App) RuntimeURL(name string) string { return a.runtimeURL(name) }

// AppStylesheetURL gives the tests the URL of the app stylesheet, with the
// hash of its content (REQ-STY-13).
func AppStylesheetURL() string { return stylesheetURL("") }
