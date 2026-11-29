package gx

import (
	"context"
	"crypto/hmac"
	"encoding/base64"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Topic is the key of a server topic with the signature of the server
// (SI-17). A loader makes the value with TopicKey and gives it to a
// component as a prop; the directive on:topic of the component listens to
// it. Code outside a request calls App.Publish with the key, and each open
// page that listens runs its action (REQ-ACT-22). A viewer cannot make a
// Topic for a different key.
type Topic string

// The signatures of a topic have a first part of their own: a room key or a
// room token is not valid as a topic key or token, and the reverse.
const (
	topicKeyDomain   = "gx.topic.key"
	topicTokenDomain = "gx.topic.token"
)

// topicAttr is the attribute of an element that listens to a topic. Its
// value is the token of the topic.
const topicAttr = "data-gx-topic"

// topicsPath is the path of the stream that carries the topics of a page.
const topicsPath = "/_gx/topics"

// topicWait is the time from the first message of a stream to its events:
// the messages of a burst give one event for each topic.
var topicWait = 250 * time.Millisecond

// topicAfter starts the wait of a stream. The tests end it themselves.
var topicAfter = time.After

// topicBeat is the time between two comments of an idle stream. A proxy
// or a load balancer can close a connection that is silent for longer, and
// the comment shows the browser that the stream is alive.
var topicBeat = 25 * time.Second

// TopicKey returns the topic with the given key, signed by the server
// (SI-17). A loader calls it for a viewer that can see the data of the
// topic: the middleware of the group of the page ran before the loader. The
// key is what the server code publishes, for example "orders:" + userID.
//
// The value is for a prop of a component. The page does not carry it: the
// directive on:topic writes a token from it (TopicToken).
func TopicKey(c *Ctx, key string) Topic {
	return Topic(base64.RawURLEncoding.EncodeToString([]byte(key)) + "." + signRoom(topicKeyDomain, key))
}

// TopicToken returns the token that the page carries for a topic: the key,
// the time of its expiry and a signature of the server over the key and that
// time (SI-17). The token does not name a component: each listener of the
// key on a page carries the same token, and App.Publish of the key reaches
// each one. Generated code calls it for on:topic. A topic that TopicKey did
// not make gives an empty token, and the page listens to nothing.
func TopicToken(topic Topic) string {
	enc, sig, ok := strings.Cut(string(topic), ".")
	if !ok {
		return ""
	}
	key, err := base64.RawURLEncoding.DecodeString(enc)
	if err != nil || !hmac.Equal([]byte(sig), []byte(signRoom(topicKeyDomain, string(key)))) {
		return ""
	}
	return topicToken(string(key))
}

// topicToken returns a token of the key with an expiry on the steps of a
// room token, so the token of one key does not change with each render.
func topicToken(key string) string {
	step := int64(roomKeyLife/2/time.Second) + 1
	return topicTokenAt(key, (time.Now().Unix()/step+3)*step)
}

func topicTokenAt(key string, unix int64) string {
	expiry := strconv.FormatInt(unix, 10)
	return base64.RawURLEncoding.EncodeToString([]byte(key)) + "." + expiry + "." + signRoom(topicTokenDomain, expiry, key)
}

// topicKeyOf returns the key and the expiry of a topic token. It returns
// false for a value that the server did not sign, and for a token after its
// expiry.
func topicKeyOf(token string) (string, time.Time, bool) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return "", time.Time{}, false
	}
	key, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil || !hmac.Equal([]byte(parts[2]), []byte(signRoom(topicTokenDomain, parts[1], string(key)))) {
		return "", time.Time{}, false
	}
	unix, err := strconv.ParseInt(parts[1], 10, 64)
	expiry := time.Unix(unix, 0)
	if err != nil || !time.Now().Before(expiry) {
		return "", time.Time{}, false
	}
	return string(key), expiry, true
}

// busTopic is the topic of the bus that carries a server topic.
func busTopic(key string) string { return "gx.topic:" + key }

// Publish tells each open page that listens to the topic key to run the
// action of its on:topic directive (REQ-ACT-22). It goes through the bus of
// the app, so a page that a different replica serves gets it too. Code in
// any goroutine can call it, with no request. The message carries no data:
// each page asks for the new state with the session of its viewer, and a
// page that is not connected does not get it.
func (a *App) Publish(ctx context.Context, key string) error {
	return a.topics.bus.Publish(ctx, busTopic(key), nil)
}

// topicHub holds the topics that a stream of this replica listens to, with
// one subscription of the bus for each topic.
type topicHub struct {
	bus    Bus
	mu     sync.Mutex
	topics map[string]*topicListeners
}

// topicListeners is the entry of one topic. ready closes when the bus
// subscription of the first stream is done; err is its error, which each
// stream that joined in that time gets too.
type topicListeners struct {
	streams map[*topicStream]bool
	cancel  func()
	ready   chan struct{}
	err     error
}

func newTopicHub(bus Bus) *topicHub {
	return &topicHub{bus: bus, topics: map[string]*topicListeners{}}
}

// topicStream is one open stream: the topics that changed since its last
// events, and the channel that wakes it.
type topicStream struct {
	mu      sync.Mutex
	changed map[string]bool
	wake    chan struct{}
}

func (s *topicStream) poke(key string) {
	s.mu.Lock()
	s.changed[key] = true
	s.mu.Unlock()
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// take returns the topics that changed, in the order of their keys, and
// clears them.
func (s *topicStream) take() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	keys := make([]string, 0, len(s.changed))
	for key := range s.changed {
		keys = append(keys, key)
	}
	clear(s.changed)
	sort.Strings(keys)
	return keys
}

// join adds a stream to the listeners of a topic. The first stream of a
// topic subscribes on the bus; a stream that joins while it subscribes
// waits for the result. When the bus refuses, each of them gets the error,
// and no stream stays with no subscription.
func (h *topicHub) join(ctx context.Context, key string, s *topicStream) error {
	h.mu.Lock()
	if t := h.topics[key]; t != nil {
		t.streams[s] = true
		h.mu.Unlock()
		<-t.ready
		return t.err
	}
	t := &topicListeners{streams: map[*topicStream]bool{s: true}, ready: make(chan struct{})}
	h.topics[key] = t
	h.mu.Unlock()
	// The subscription outlives the request of the first stream.
	cancel, err := h.bus.Subscribe(context.WithoutCancel(ctx), busTopic(key), func([]byte) { h.deliver(key) })
	h.mu.Lock()
	defer h.mu.Unlock()
	defer close(t.ready)
	if err != nil {
		t.err = err
		if h.topics[key] == t {
			delete(h.topics, key)
		}
		return err
	}
	if h.topics[key] != t {
		// Each stream left while the bus subscribed.
		cancel()
		return nil
	}
	t.cancel = cancel
	return nil
}

func (h *topicHub) leave(key string, s *topicStream) {
	h.mu.Lock()
	t := h.topics[key]
	var cancel func()
	if t != nil {
		delete(t.streams, s)
		if len(t.streams) == 0 {
			delete(h.topics, key)
			cancel = t.cancel
		}
	}
	h.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// deliver tells each stream of the topic that the topic changed.
func (h *topicHub) deliver(key string) {
	h.mu.Lock()
	t := h.topics[key]
	var streams []*topicStream
	if t != nil {
		for s := range t.streams {
			streams = append(streams, s)
		}
	}
	h.mu.Unlock()
	for _, s := range streams {
		s.poke(key)
	}
}

// serveTopics streams the topics of one page (REQ-ACT-22). The query holds
// one parameter t for each token of the page. A token that the server did
// not sign, or that expired, gets 403 (SI-17). An event gx-topic carries the
// first part of the token of a topic that changed; the runtime runs the
// action of each element with that token. Before the first expiry of a
// token, the event gx-topic-key gives the page a new token for each topic,
// and the page opens the stream again with them.
func (a *App) serveTopics(w http.ResponseWriter, r *http.Request) {
	tokens := r.URL.Query()["t"]
	if len(tokens) == 0 {
		http.Error(w, "gx: the stream names no topic", http.StatusBadRequest)
		return
	}
	// A page can carry two tokens of one key, from two renders: the later
	// expiry counts.
	expiries := map[string]time.Time{}
	for _, token := range tokens {
		key, expiry, ok := topicKeyOf(token)
		if !ok {
			http.Error(w, http.StatusText(http.StatusForbidden), http.StatusForbidden)
			return
		}
		if expiry.After(expiries[key]) {
			expiries[key] = expiry
		}
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "gx: the connection cannot stream", http.StatusInternalServerError)
		return
	}
	stream := &topicStream{changed: map[string]bool{}, wake: make(chan struct{}, 1)}
	keys := make([]string, 0, len(expiries))
	first := time.Time{}
	for key, expiry := range expiries {
		keys = append(keys, key)
		if first.IsZero() || expiry.Before(first) {
			first = expiry
		}
	}
	sort.Strings(keys)
	for i, key := range keys {
		if err := a.topics.join(r.Context(), key, stream); err != nil {
			for _, joined := range keys[:i] {
				a.topics.leave(joined, stream)
			}
			http.Error(w, "gx: the bus refused the topic", http.StatusServiceUnavailable)
			return
		}
	}
	defer func() {
		for _, key := range keys {
			a.topics.leave(key, stream)
		}
	}()
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, ": gx topics\n\n")
	flusher.Flush()
	// The page gets new tokens at half of the life of its first token, and
	// opens the stream again with them. The stream ends at the expiry of
	// that token.
	renew := time.NewTimer(time.Until(first) - roomKeyLife/2)
	defer renew.Stop()
	renewed := false
	// An idle stream sends a comment, so no proxy closes it.
	beat := time.NewTicker(topicBeat)
	defer beat.Stop()
	// wait runs from the first message of a burst to the events.
	var wait <-chan time.Time
	for {
		select {
		case <-r.Context().Done():
			return
		case <-beat.C:
			if _, err := io.WriteString(w, ": beat\n\n"); err != nil {
				return
			}
			flusher.Flush()
		case <-renew.C:
			if renewed || !time.Now().Before(first) {
				return
			}
			fresh := make([]string, len(keys))
			for i, key := range keys {
				fresh[i] = topicToken(key)
			}
			if _, err := io.WriteString(w, "event: gx-topic-key\ndata: "+strings.Join(fresh, " ")+"\n\n"); err != nil {
				return
			}
			flusher.Flush()
			renewed = true
			renew.Reset(time.Until(first))
		case <-stream.wake:
			if wait == nil {
				wait = topicAfter(topicWait)
			}
		case <-wait:
			wait = nil
			var b strings.Builder
			for _, key := range stream.take() {
				b.WriteString("event: gx-topic\ndata: ")
				b.WriteString(base64.RawURLEncoding.EncodeToString([]byte(key)))
				b.WriteString("\n\n")
			}
			if b.Len() == 0 {
				continue
			}
			if _, err := io.WriteString(w, b.String()); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}
