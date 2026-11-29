package gx_test

import (
	"bufio"
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alternayte/gx"
)

// topicApp is an app with the bus and the secret of the tests.
func topicApp(t *testing.T, bus gx.Bus) (*gx.App, *httptest.Server) {
	t.Helper()
	app := gx.New(gx.Config{Bus: bus, Secret: []byte("test-secret")})
	srv := httptest.NewServer(app)
	t.Cleanup(srv.Close)
	return app, srv
}

// topicToken returns the token that a page carries for the key.
func topicToken(key string) string { return gx.TopicToken(gx.TopicKey(nil, key)) }

// topicEvent is one event of a topic stream.
type topicEvent struct{ name, data string }

// openTopics reads the topic stream for the tokens. It returns the status
// and a channel of the events.
func openTopics(t *testing.T, srv *httptest.Server, tokens ...string) (int, <-chan topicEvent, *http.Response) {
	t.Helper()
	q := url.Values{"t": tokens}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	req, _ := http.NewRequestWithContext(ctx, "GET", srv.URL+"/_gx/topics?"+q.Encode(), nil)
	req.Header.Set("Accept", "text/event-stream")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { res.Body.Close() })
	out := make(chan topicEvent, 64)
	if res.StatusCode != http.StatusOK {
		return res.StatusCode, out, res
	}
	reader := bufio.NewReader(res.Body)
	// The first line says that the stream is open: the stream listens.
	if line, _ := reader.ReadString('\n'); !strings.HasPrefix(line, ": gx topics") {
		t.Fatalf("the stream starts with %q", line)
	}
	go func() {
		defer close(out)
		var ev topicEvent
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				return
			}
			line = strings.TrimRight(line, "\n")
			switch {
			case strings.HasPrefix(line, "event: "):
				ev.name = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: "):
				ev.data = strings.TrimPrefix(line, "data: ")
			case line == "" && ev.name != "":
				out <- ev
				ev = topicEvent{}
			}
		}
	}()
	return res.StatusCode, out, res
}

// topicOf returns the first part of a token: the data of an event of its
// topic.
func topicOf(key string) string { return base64.RawURLEncoding.EncodeToString([]byte(key)) }

func nextTopic(t *testing.T, ch <-chan topicEvent, within time.Duration) topicEvent {
	t.Helper()
	select {
	case ev, ok := <-ch:
		if !ok {
			t.Fatal("the stream ended")
		}
		return ev
	case <-time.After(within):
		t.Fatal("no event came from the stream")
		return topicEvent{}
	}
}

func noTopic(t *testing.T, ch <-chan topicEvent, within time.Duration) {
	t.Helper()
	select {
	case ev, ok := <-ch:
		if ok {
			t.Fatalf("the stream sent %+v, want no event", ev)
		}
	case <-time.After(within):
	}
}

// nextWait returns the next wait that a topic stream starts.
func nextWait(t *testing.T, waits <-chan gx.TopicWaitEnd) gx.TopicWaitEnd {
	t.Helper()
	select {
	case w := <-waits:
		return w
	case <-time.After(10 * time.Second):
		t.Fatal("no stream started its wait")
		return gx.TopicWaitEnd{}
	}
}

// TestREQ_ACT_22_PublishReachesAStream checks that a Publish from a
// goroutine with no request reaches the stream of a page that listens to the
// key after the wait of the stream, and no stream of a different key. The
// stream goes through the compressing writer, and each event reaches the
// page at once (REQ-ACT-22, REQ-RTE-21). The test ends the wait itself, so
// the load of the machine does not change the result.
func TestREQ_ACT_22_PublishReachesAStream(t *testing.T) {
	waits, restore := gx.HoldTopicWait()
	defer restore()
	app, srv := topicApp(t, nil)
	status, one, res := openTopics(t, srv, topicToken("orders:1"), topicToken("stock"))
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200", status)
	}
	if !res.Uncompressed {
		t.Error("the stream is not compressed: the client asked for gzip")
	}
	_, two, _ := openTopics(t, srv, topicToken("orders:2"))
	go func() {
		if err := app.Publish(context.Background(), "orders:1"); err != nil {
			t.Error(err)
		}
	}()
	w := nextWait(t, waits)
	if w.Wait != 250*time.Millisecond {
		t.Errorf("the stream waits %v, want 250 ms", w.Wait)
	}
	select {
	case ev := <-one:
		t.Fatalf("the stream sent %+v before the end of its wait", ev)
	default:
	}
	w.End <- time.Now()
	ev := nextTopic(t, one, 10*time.Second)
	if ev.name != "gx-topic" || ev.data != topicOf("orders:1") {
		t.Fatalf("event = %+v, want gx-topic for orders:1", ev)
	}
	noTopic(t, two, 400*time.Millisecond)
	select {
	case w := <-waits:
		t.Fatalf("a second stream started a wait of %v: a different key woke it", w.Wait)
	default:
	}
	noTopic(t, one, 100*time.Millisecond)
}

// TestREQ_ACT_22_BurstGivesOneEvent checks the coalescing of a stream: 100
// Publish calls inside the wait of the stream give one event for each topic
// that changed (REQ-ACT-22). The test ends the wait after the burst, so the
// burst is inside it on a machine of each load. A last key after the events
// shows that no second event of a topic came before it.
func TestREQ_ACT_22_BurstGivesOneEvent(t *testing.T) {
	waits, restore := gx.HoldTopicWait()
	defer restore()
	app, srv := topicApp(t, nil)
	_, events, _ := openTopics(t, srv, topicToken("orders:1"), topicToken("stock"), topicToken("zz:last"))
	for i := 0; i < 100; i++ {
		_ = app.Publish(context.Background(), "orders:1")
		if i == 50 {
			_ = app.Publish(context.Background(), "stock")
		}
	}
	nextWait(t, waits).End <- time.Now()
	got := map[string]int{}
	for len(got) < 2 {
		got[nextTopic(t, events, 10*time.Second).data]++
	}
	// End each later wait at once, then send the last key.
	done := make(chan struct{})
	defer close(done)
	go func() {
		for {
			select {
			case w := <-waits:
				w.End <- time.Now()
			case <-done:
				return
			}
		}
	}()
	_ = app.Publish(context.Background(), "zz:last")
	for got[topicOf("zz:last")] == 0 {
		got[nextTopic(t, events, 10*time.Second).data]++
	}
	if got[topicOf("orders:1")] != 1 || got[topicOf("stock")] != 1 || len(got) != 3 {
		t.Fatalf("events = %v, want one event for each topic", got)
	}
}

// slowBus is a bus whose Subscribe waits for release and then fails.
type slowBus struct {
	release chan struct{}
	calls   chan string
}

func (b *slowBus) Publish(context.Context, string, []byte) error { return nil }

func (b *slowBus) Subscribe(_ context.Context, topic string, _ func([]byte)) (func(), error) {
	b.calls <- topic
	<-b.release
	return nil, errors.New("the bus is down")
}

// TestREQ_ACT_22_RefusedSubscribeReachesEachStream checks that a stream that
// joins a topic while the first stream of the topic subscribes on the bus
// gets the error of that subscription too: it answers 503, and no stream
// stays open with no subscription (REQ-ACT-22).
func TestREQ_ACT_22_RefusedSubscribeReachesEachStream(t *testing.T) {
	bus := &slowBus{release: make(chan struct{}), calls: make(chan string, 4)}
	app, srv := topicApp(t, bus)
	var once sync.Once
	release := func() { once.Do(func() { close(bus.release) }) }
	t.Cleanup(release)
	statuses := make(chan int, 2)
	// A stream stays open until the end of the test, so it stays in the
	// topic.
	open := func() {
		res, err := http.Get(srv.URL + "/_gx/topics?t=" + url.QueryEscape(topicToken("orders:1")))
		if err != nil {
			statuses <- 0
			return
		}
		t.Cleanup(func() { res.Body.Close() })
		statuses <- res.StatusCode
	}
	go open()
	<-bus.calls
	go open()
	deadline := time.Now().Add(10 * time.Second)
	for app.TopicStreams("orders:1") < 2 {
		if time.Now().After(deadline) {
			t.Fatal("the second stream did not join the topic")
		}
		time.Sleep(5 * time.Millisecond)
	}
	release()
	for i := 0; i < 2; i++ {
		select {
		case status := <-statuses:
			if status != http.StatusServiceUnavailable {
				t.Errorf("stream %d: status %d, want 503", i, status)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("stream %d did not answer: it stays with no subscription", i)
		}
	}
	if extra := len(bus.calls); extra != 0 {
		t.Errorf("the bus got %d more subscriptions, want one for the topic", extra)
	}
}

// TestREQ_ACT_22_StreamSendsAHeartbeat checks that an idle topic stream
// sends a comment at each beat, so that no proxy closes it (REQ-ACT-22).
func TestREQ_ACT_22_StreamSendsAHeartbeat(t *testing.T) {
	defer gx.SetTopicBeat(20 * time.Millisecond)()
	_, srv := topicApp(t, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", srv.URL+"/_gx/topics?t="+url.QueryEscape(topicToken("orders:1")), nil)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	lines := make(chan string, 16)
	go func() {
		reader := bufio.NewReader(res.Body)
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				close(lines)
				return
			}
			lines <- strings.TrimRight(line, "\n")
		}
	}()
	for beats := 0; beats < 2; {
		select {
		case line, ok := <-lines:
			if !ok {
				t.Fatal("the stream ended")
			}
			if line == ": beat" {
				beats++
			}
		case <-time.After(10 * time.Second):
			t.Fatal("the idle stream sent no beat")
		}
	}
}

// TestREQ_ACT_22_PublishAcrossReplicas checks that two apps that share one
// bus reach the pages of each other, and that two apps with no bus do not
// (REQ-ACT-22).
func TestREQ_ACT_22_PublishAcrossReplicas(t *testing.T) {
	bus := &relayBus{}
	first, _ := topicApp(t, bus)
	_, second := topicApp(t, bus)
	_, events, _ := openTopics(t, second, topicToken("orders:1"))
	if err := first.Publish(context.Background(), "orders:1"); err != nil {
		t.Fatal(err)
	}
	if ev := nextTopic(t, events, time.Second); ev.data != topicOf("orders:1") {
		t.Fatalf("event = %+v, want orders:1", ev)
	}

	alone, _ := topicApp(t, nil)
	_, other := topicApp(t, nil)
	_, lonely, _ := openTopics(t, other, topicToken("orders:1"))
	_ = alone.Publish(context.Background(), "orders:1")
	noTopic(t, lonely, 400*time.Millisecond)
}

// TestSI_17_TopicTokenIsSigned checks that the stream refuses with 403 a
// token that the server did not sign, an edited token, an expired token and
// a room token, and that a topic token is not valid at a room. A topic that
// TopicKey did not make gives no token (SI-17).
func TestSI_17_TopicTokenIsSigned(t *testing.T) {
	_, srv := topicApp(t, nil)
	good := topicToken("orders:1")
	parts := strings.Split(good, ".")
	edited := topicOf("orders:2") + "." + parts[1] + "." + parts[2]
	for name, token := range map[string]string{
		"edited key":   edited,
		"expired":      gx.TopicTokenAt("orders:1", time.Now().Add(-time.Second)),
		"later expiry": parts[0] + ".9999999999." + parts[2],
		"room token":   string(gx.RoomTokenAt("", "orders:1", time.Now().Add(time.Hour))),
		"unsigned":     parts[0] + "." + parts[1] + ".x",
	} {
		if status, _, _ := openTopics(t, srv, good, token); status != http.StatusForbidden {
			t.Errorf("%s: status %d, want 403", name, status)
		}
	}
	if status, _, _ := openTopics(t, srv); status != http.StatusBadRequest {
		t.Errorf("no token: status %d, want 400", status)
	}
	if got := gx.TopicToken(gx.Topic(gx.RoomKey(nil, "orders:1"))); got != "" {
		t.Errorf("TopicToken of a room key = %q, want none", got)
	}
	if got := gx.TopicToken(gx.Topic(topicOf("orders:1") + ".sig")); got != "" {
		t.Errorf("TopicToken of an unsigned topic = %q, want none", got)
	}

	// A topic token is not a room token.
	rooms := roomApp(t, nil)
	if _, status := roomViewer(t, rooms, gx.Room(good)); status != http.StatusForbidden {
		t.Errorf("a topic token at a room: status %d, want 403", status)
	}
}

// TestSI_17_TopicStreamRenewsTheTokens checks that the stream gives the
// page a new token for each topic before the first expiry of its tokens,
// and ends at that expiry (SI-17).
func TestSI_17_TopicStreamRenewsTheTokens(t *testing.T) {
	_, srv := topicApp(t, nil)
	// The first token is at less than half of its life.
	old := gx.TopicTokenAt("orders:1", time.Now().Add(2*time.Second))
	_, events, _ := openTopics(t, srv, old, topicToken("stock"))
	ev := nextTopic(t, events, 5*time.Second)
	fresh := strings.Fields(ev.data)
	if ev.name != "gx-topic-key" || len(fresh) != 2 {
		t.Fatalf("event = %+v, want gx-topic-key with two tokens", ev)
	}
	if fresh[0] == old || !strings.HasPrefix(fresh[0], topicOf("orders:1")+".") || !strings.HasPrefix(fresh[1], topicOf("stock")+".") {
		t.Fatalf("tokens = %v, want a new token for orders:1 and for stock", fresh)
	}
	if status, _, _ := openTopics(t, srv, fresh...); status != http.StatusOK {
		t.Errorf("a stream with the new tokens: status %d, want 200", status)
	}
	select {
	case _, ok := <-events:
		if ok {
			t.Fatal("the stream sent a second event, want its end")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the stream did not end at the expiry of its first token")
	}
}

// TestNFR_04_TopicModuleOnlyWithTopic checks that a page with an element
// that listens to a topic loads topic.js and names it in its Link header,
// and that a page with an action and no topic does not load it (NFR-04).
func TestNFR_04_TopicModuleOnlyWithTopic(t *testing.T) {
	serve := func(view func() gx.Node) (string, string) {
		page := gx.Page(func(*gx.Ctx, nfr04Route) (struct{}, error) { return struct{}{}, nil },
			func(struct{}) gx.Node { return view() })
		app := gx.New(gx.Config{Adapter: &nfr04Adapter{}})
		app.Group("/", gx.Collect(page))
		rec := httptest.NewRecorder()
		app.ServeHTTP(rec, httptest.NewRequest("GET", "/nfr04", nil))
		return rec.Body.String(), strings.Join(rec.Header().Values("Link"), ", ")
	}
	body, links := serve(func() gx.Node {
		return gx.El("ul", gx.Attrs{
			gx.On("topic", "POST", "/orders/fresh", ""),
			{Key: "data-gx-topic", Value: topicToken("orders:1")},
		})
	})
	if !hasRuntime(body, "topic.js") || !strings.Contains(links, "/topic.js>; rel=modulepreload") {
		t.Fatalf("a page with on:topic: topic.js is missing:\n%s\nLink: %s", body, links)
	}
	body, links = serve(func() gx.Node {
		return gx.El("button", gx.Attrs{gx.On("click", "POST", "/orders/fresh", "")})
	})
	if namesRuntime(body, "topic.js") || strings.Contains(links, "topic.js") {
		t.Fatalf("a page with no on:topic loads topic.js:\n%s\nLink: %s", body, links)
	}
}
