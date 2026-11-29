package gx_test

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/alternayte/gx"
	"github.com/andybalholm/brotli"
)

// cacheRoute is the input of the page of the cache tests.
type cacheRoute struct{}

func (cacheRoute) Pattern() string          { return "GET /cache" }
func (cacheRoute) Bind(*http.Request) error { return nil }

// otherRuntimeAdapter is nfr04Adapter with a different runtime file: a
// deploy with a changed runtime.
type otherRuntimeAdapter struct{ nfr04Adapter }

func (otherRuntimeAdapter) Assets() map[string][]byte {
	return map[string][]byte{"nfr04-adapter.js": []byte("// nfr04 adapter, the next build")}
}

// cacheApp returns an app with a page of more than 1 KB that uses a signal,
// so it loads the runtime.
func cacheApp(t *testing.T, cfg gx.Config) *gx.App {
	t.Helper()
	page := gx.Page(func(*gx.Ctx, cacheRoute) (struct{}, error) { return struct{}{}, nil },
		func(struct{}) gx.Node {
			return gx.El("div", gx.Attrs{{Key: "data-signals", Value: `{"n":1}`}},
				gx.Text(strings.Repeat("A row of the page. ", 200)))
		})
	if cfg.Adapter == nil {
		cfg.Adapter = &nfr04Adapter{}
	}
	app := gx.New(cfg)
	app.Group("/", gx.Collect(page))
	return app
}

func fetch(app http.Handler, method, path string, header ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	rec := httptest.NewRecorder()
	app.ServeHTTP(rec, req)
	return rec
}

// decode returns the identity bytes of an answer.
func decode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var r io.Reader = rec.Body
	switch rec.Header().Get("Content-Encoding") {
	case "br":
		r = brotli.NewReader(rec.Body)
	case "gzip":
		zr, err := gzip.NewReader(rec.Body)
		if err != nil {
			t.Fatal(err)
		}
		r = zr
	case "":
	default:
		t.Fatalf("Content-Encoding = %q", rec.Header().Get("Content-Encoding"))
	}
	b, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestREQ_RTE_21_HashedRuntimeURLs checks that a page names each runtime file
// below one hash of the runtime set, that the URL answers with a cache of
// one year, and that a changed runtime gives a new hash (REQ-RTE-21, NFR-04).
func TestREQ_RTE_21_HashedRuntimeURLs(t *testing.T) {
	app := cacheApp(t, gx.Config{})
	page := fetch(app, "GET", "/cache").Body.String()
	urls := regexp.MustCompile(`src="(/_gx/v/([0-9a-f]{12})/[a-z0-9-]+\.js)"`).FindAllStringSubmatch(page, -1)
	if len(urls) != 2 {
		t.Fatalf("the page names %d runtime files below a hash, want gx.js and the adapter:\n%s", len(urls), page)
	}
	if urls[0][2] != urls[1][2] {
		t.Errorf("the runtime files are below two hashes: %s and %s", urls[0][1], urls[1][1])
	}
	if regexp.MustCompile(`src="/_gx/[a-z0-9-]+\.js"`).MatchString(page) {
		t.Errorf("the page names an old runtime URL:\n%s", page)
	}
	gxURL := app.RuntimeURL("gx.js")
	if urls[0][1] != gxURL {
		t.Errorf("the page names %s, want %s", urls[0][1], gxURL)
	}
	rec := fetch(app, "GET", gxURL)
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "public, max-age=31536000, immutable" {
		t.Fatalf("GET %s = %d, Cache-Control %q", gxURL, rec.Code, rec.Header().Get("Cache-Control"))
	}
	if old := fetch(app, "GET", "/_gx/gx.js"); rec.Body.String() != old.Body.String() || rec.Body.Len() == 0 {
		t.Errorf("the hashed URL and the old URL answer different files")
	}
	// gx.js imports island.js and tool.js by a relative URL: they are in
	// the same directory.
	if rec := fetch(app, "GET", app.RuntimeURL("island.js")); rec.Code != http.StatusOK {
		t.Errorf("GET %s = %d", app.RuntimeURL("island.js"), rec.Code)
	}
	// A hash of a different build gets the file of this build, which the
	// browser does not keep under that URL: in a rolling deploy a page of
	// one replica asks a different replica for its files.
	stale := func(app *gx.App, url, name string) {
		t.Helper()
		rec := fetch(app, "GET", url)
		if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-cache" || rec.Body.String() != fetch(app, "GET", "/_gx/"+name).Body.String() {
			t.Errorf("GET %s = %d, Cache-Control %q, want 200, no-cache and the %s of this build", url, rec.Code, rec.Header().Get("Cache-Control"), name)
		}
	}
	stale(app, "/_gx/v/000000000000/gx.js", "gx.js")
	if rec := fetch(app, "GET", "/_gx/v/000000000000/nofile.js"); rec.Code != http.StatusNotFound {
		t.Errorf("a file that is not in the set: status %d, want 404", rec.Code)
	}

	next := cacheApp(t, gx.Config{Adapter: &otherRuntimeAdapter{}})
	if next.RuntimeURL("gx.js") == gxURL {
		t.Errorf("a changed runtime file keeps the hash %s", gxURL)
	}
	// An open page of the build before imports island.js below its hash.
	stale(next, gxURL, "gx.js")
	stale(next, strings.Replace(gxURL, "gx.js", "island.js", 1), "island.js")
}

// TestREQ_RTE_21_OldRuntimeURL checks that the old URL of a runtime file
// stays, with no-cache and an entity tag, for a widget host and a page in a
// cache (REQ-RTE-21).
func TestREQ_RTE_21_OldRuntimeURL(t *testing.T) {
	app := cacheApp(t, gx.Config{})
	rec := fetch(app, "GET", "/_gx/gx.js")
	tag := rec.Header().Get("ETag")
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-cache" || tag == "" ||
		rec.Header().Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("GET /_gx/gx.js = %d, Cache-Control %q, ETag %q", rec.Code, rec.Header().Get("Cache-Control"), tag)
	}
	if again := fetch(app, "GET", "/_gx/gx.js", "If-None-Match", tag); again.Code != http.StatusNotModified || again.Body.Len() != 0 {
		t.Errorf("a request with the tag: status %d, %d bytes, want 304", again.Code, again.Body.Len())
	}
	// The compressed form has a weak tag of the same file, and the tag
	// still matches.
	br := fetch(app, "GET", "/_gx/gx.js", "Accept-Encoding", "br")
	if br.Header().Get("Content-Encoding") != "br" || br.Header().Get("ETag") != "W/"+tag {
		t.Fatalf("br: Content-Encoding %q, ETag %q, want br and W/%s", br.Header().Get("Content-Encoding"), br.Header().Get("ETag"), tag)
	}
	if decode(t, br) != rec.Body.String() {
		t.Errorf("the brotli form is not the file")
	}
	if again := fetch(app, "GET", "/_gx/gx.js", "Accept-Encoding", "br", "If-None-Match", "W/"+tag); again.Code != http.StatusNotModified {
		t.Errorf("a request with the weak tag: status %d, want 304", again.Code)
	}
}

// TestREQ_STY_13_HashedAppStylesheet checks that a page links the app
// stylesheet by the hash of its content, that the URL answers with a cache
// of one year, and that /_gx/app.css stays with an entity tag (REQ-STY-13).
func TestREQ_STY_13_HashedAppStylesheet(t *testing.T) {
	css := []byte(".cache-rule{color:red}")
	gx.SetStylesheet(css)
	t.Cleanup(func() { gx.SetStylesheet(nil) })
	app := cacheApp(t, gx.Config{})
	url := gx.AppStylesheetURL()
	if !regexp.MustCompile(`^/_gx/app\.[0-9a-f]{12}\.css$`).MatchString(url) {
		t.Fatalf("the stylesheet URL is %q", url)
	}
	if page := fetch(app, "GET", "/cache").Body.String(); !strings.Contains(page, `<link rel="stylesheet" href="`+url+`">`) {
		t.Fatalf("the page does not link %s:\n%s", url, page)
	}
	rec := fetch(app, "GET", url)
	if rec.Code != http.StatusOK || rec.Body.String() != string(css) || rec.Header().Get("Cache-Control") != "public, max-age=31536000, immutable" {
		t.Fatalf("GET %s = %d, body %q, Cache-Control %q", url, rec.Code, rec.Body.String(), rec.Header().Get("Cache-Control"))
	}
	old := fetch(app, "GET", "/_gx/app.css")
	tag := old.Header().Get("ETag")
	if old.Code != http.StatusOK || old.Header().Get("Cache-Control") != "no-cache" || tag == "" {
		t.Fatalf("GET /_gx/app.css = %d, Cache-Control %q, ETag %q", old.Code, old.Header().Get("Cache-Control"), tag)
	}
	if again := fetch(app, "GET", "/_gx/app.css", "If-None-Match", tag); again.Code != http.StatusNotModified {
		t.Errorf("a request with the tag: status %d, want 304", again.Code)
	}
	// The name of a different build gets the stylesheet of this build,
	// which the browser does not keep under that name.
	if rec := fetch(app, "GET", "/_gx/app.000000000000.css"); rec.Code != http.StatusOK || rec.Body.String() != string(css) ||
		rec.Header().Get("Cache-Control") != "no-cache" {
		t.Errorf("a hash of different content: status %d, body %q, Cache-Control %q, want 200, the stylesheet and no-cache",
			rec.Code, rec.Body.String(), rec.Header().Get("Cache-Control"))
	}
	gx.SetStylesheet([]byte(".cache-rule{color:blue}"))
	if gx.AppStylesheetURL() == url {
		t.Errorf("a changed stylesheet keeps the URL %s", url)
	}
}

// TestREQ_RTE_21_PublicFileETag checks that a public file has an entity tag
// of its content and no-cache, and that a request with the tag gets 304
// (REQ-RTE-21, NFR-08).
func TestREQ_RTE_21_PublicFileETag(t *testing.T) {
	public := fstest.MapFS{"logo.svg": {Data: []byte(`<svg xmlns="http://www.w3.org/2000/svg"></svg>`)}}
	app := cacheApp(t, gx.Config{Public: public})
	rec := fetch(app, "GET", "/logo.svg")
	tag := rec.Header().Get("ETag")
	if rec.Code != http.StatusOK || tag == "" || rec.Header().Get("Cache-Control") != "public, no-cache" {
		t.Fatalf("GET /logo.svg = %d, ETag %q, Cache-Control %q", rec.Code, tag, rec.Header().Get("Cache-Control"))
	}
	again := fetch(app, "GET", "/logo.svg", "If-None-Match", tag)
	if again.Code != http.StatusNotModified || again.Body.Len() != 0 {
		t.Errorf("a second request with the tag: status %d, %d bytes, want 304", again.Code, again.Body.Len())
	}
	public["logo.svg"] = &fstest.MapFile{Data: []byte(`<svg xmlns="http://www.w3.org/2000/svg"><g/></svg>`)}
	if changed := fetch(app, "GET", "/logo.svg", "If-None-Match", tag); changed.Code != http.StatusOK || changed.Header().Get("ETag") == tag {
		t.Errorf("a changed file: status %d, ETag %q, want 200 with a new tag", changed.Code, changed.Header().Get("ETag"))
	}
}

// TestREQ_RTE_21_Compression checks the choice of the encoding: brotli when
// the client accepts it, else gzip, else none; no compression for a small
// answer or with DisableCompression; a weak tag for a compressed page that
// still gives 304 (REQ-RTE-21).
func TestREQ_RTE_21_Compression(t *testing.T) {
	app := cacheApp(t, gx.Config{})
	identity := fetch(app, "GET", "/cache")
	if identity.Header().Get("Content-Encoding") != "" || !strings.Contains(identity.Body.String(), "A row of the page.") {
		t.Fatalf("no Accept-Encoding: Content-Encoding %q", identity.Header().Get("Content-Encoding"))
	}
	for _, tt := range []struct{ accept, want string }{
		{"br", "br"},
		{"gzip, deflate, br", "br"},
		{"gzip", "gzip"},
		{"br;q=0, gzip", "gzip"},
		{"deflate", ""},
	} {
		rec := fetch(app, "GET", "/cache", "Accept-Encoding", tt.accept)
		if got := rec.Header().Get("Content-Encoding"); got != tt.want {
			t.Errorf("Accept-Encoding %q: Content-Encoding %q, want %q", tt.accept, got, tt.want)
			continue
		}
		if !strings.Contains(rec.Header().Get("Vary"), "Accept-Encoding") {
			t.Errorf("Accept-Encoding %q: Vary %q", tt.accept, rec.Header().Get("Vary"))
		}
		if got := decode(t, rec); got != identity.Body.String() {
			t.Errorf("Accept-Encoding %q: the decoded page is not the page", tt.accept)
		}
		if tt.want != "" && rec.Header().Get("ETag") != "W/"+identity.Header().Get("ETag") {
			t.Errorf("Accept-Encoding %q: ETag %q, want the weak form of %q", tt.accept, rec.Header().Get("ETag"), identity.Header().Get("ETag"))
		}
	}
	br := fetch(app, "GET", "/cache", "Accept-Encoding", "br")
	if again := fetch(app, "GET", "/cache", "Accept-Encoding", "br", "If-None-Match", br.Header().Get("ETag")); again.Code != http.StatusNotModified {
		t.Errorf("a compressed page with its tag: status %d, want 304", again.Code)
	}

	// The runtime files are compressed once; the answer is the same file.
	asset := fetch(app, "GET", app.RuntimeURL("gx.js"), "Accept-Encoding", "br")
	if asset.Header().Get("Content-Encoding") != "br" || decode(t, asset) != fetch(app, "GET", app.RuntimeURL("gx.js")).Body.String() {
		t.Errorf("gx.js with br: Content-Encoding %q", asset.Header().Get("Content-Encoding"))
	}

	// An answer under 1 KB goes out as it is.
	if small := fetch(app, "GET", "/_gx/nfr04-adapter.js", "Accept-Encoding", "br"); small.Header().Get("Content-Encoding") != "" || small.Body.String() != "// nfr04 adapter" {
		t.Errorf("a small file: Content-Encoding %q, body %q", small.Header().Get("Content-Encoding"), small.Body.String())
	}
	tiny := gx.Page(func(*gx.Ctx, nfr04Route) (struct{}, error) { return struct{}{}, nil },
		func(struct{}) gx.Node { return gx.El("p", nil, gx.Text("Small")) })
	app.Group("/", gx.Collect(tiny))
	if small := fetch(app, "GET", "/nfr04", "Accept-Encoding", "br"); small.Header().Get("Content-Encoding") != "" || !strings.Contains(small.Body.String(), "Small") {
		t.Errorf("a small page: Content-Encoding %q", small.Header().Get("Content-Encoding"))
	}

	off := cacheApp(t, gx.Config{DisableCompression: true})
	for _, path := range []string{"/cache", off.RuntimeURL("gx.js"), "/_gx/gx.js"} {
		if rec := fetch(off, "GET", path, "Accept-Encoding", "br, gzip"); rec.Header().Get("Content-Encoding") != "" || rec.Code != http.StatusOK {
			t.Errorf("DisableCompression: GET %s = %d, Content-Encoding %q", path, rec.Code, rec.Header().Get("Content-Encoding"))
		}
	}
}

// streamRoute writes one frame of an event stream, flushes, and waits for
// the test before it writes the second frame.
type streamRoute struct{ release chan struct{} }

func (streamRoute) Pattern() string { return "GET /stream" }

func (s streamRoute) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	rc := http.NewResponseController(w)
	_, _ = io.WriteString(w, "event: datastar-patch-signals\ndata: signals {\"n\":1}\n\n")
	_ = rc.Flush()
	<-s.release
	_, _ = io.WriteString(w, "event: datastar-patch-signals\ndata: signals {\"n\":2}\n\n")
	_ = rc.Flush()
}

// TestREQ_RTE_21_EventStreamFlushesEachFrame checks that a compressed event
// stream sends each frame at its flush: the client reads the first frame
// while the handler still runs (REQ-RTE-21).
func TestREQ_RTE_21_EventStreamFlushesEachFrame(t *testing.T) {
	for _, encoding := range []string{"br", "gzip"} {
		t.Run(encoding, func(t *testing.T) {
			route := streamRoute{release: make(chan struct{})}
			app := gx.New(gx.Config{Adapter: &nfr04Adapter{}})
			app.Group("/", gx.Collect(route))
			srv := httptest.NewServer(app)
			defer srv.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			req, err := http.NewRequestWithContext(ctx, "GET", srv.URL+"/stream", nil)
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Accept", "text/event-stream")
			// A header of the request turns off the decoding of the
			// transport: the test reads the bytes of the wire.
			req.Header.Set("Accept-Encoding", encoding)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if got := resp.Header.Get("Content-Encoding"); got != encoding {
				t.Fatalf("Content-Encoding = %q, want %q", got, encoding)
			}
			var body io.Reader
			if encoding == "br" {
				body = brotli.NewReader(resp.Body)
			} else {
				zr, err := gzip.NewReader(resp.Body)
				if err != nil {
					t.Fatal(err)
				}
				body = zr
			}
			frames := bufio.NewReader(body)
			readFrame := func() string {
				var b bytes.Buffer
				for {
					line, err := frames.ReadString('\n')
					b.WriteString(line)
					if err != nil {
						t.Fatalf("read after %q: %v", b.String(), err)
					}
					if line == "\n" {
						return b.String()
					}
				}
			}
			if first := readFrame(); !strings.Contains(first, `{"n":1}`) {
				t.Fatalf("first frame = %q", first)
			}
			// The handler still waits: the first frame came at its flush.
			close(route.release)
			if second := readFrame(); !strings.Contains(second, `{"n":2}`) {
				t.Fatalf("second frame = %q", second)
			}
		})
	}
}

// TestREQ_RTE_11_HeadLinks checks the head links: a font preload writes as,
// type and crossorigin; two preload links both stay, as links of one rel
// with two hrefs; a link with the same rel and href merges; a canonical and
// a manifest merge by rel (REQ-RTE-11).
func TestREQ_RTE_11_HeadLinks(t *testing.T) {
	font := gx.Link{Rel: "preload", Href: "/fonts/a.woff2", As: "font", Type: "font/woff2", CrossOrigin: "anonymous"}
	layout := gx.Head(gx.HeadProps{Links: []gx.Link{
		font,
		{Rel: "canonical", Href: "https://example.test/"},
		{Rel: "manifest", Href: "/old.webmanifest"},
		{Rel: "stylesheet", Href: "/a.css"},
	}})
	page := gx.Head(gx.HeadProps{Links: []gx.Link{
		{Rel: "preload", Href: "/fonts/b.woff2", As: "font", Type: "font/woff2", CrossOrigin: "anonymous"},
		{Rel: "canonical", Href: "https://example.test/page"},
		{Rel: "manifest", Href: "/app.webmanifest"},
		{Rel: "stylesheet", Href: "/a.css", Type: "text/css"},
	}})
	body := serveFragment(t, func() gx.Node {
		return gx.Frag(layout, gx.El("main", nil, page, gx.Text("content")))
	})
	head, _, _ := strings.Cut(body, "</head>")
	for _, want := range []string{
		`<link rel="preload" href="/fonts/a.woff2" as="font" type="font/woff2" crossorigin="anonymous">`,
		`<link rel="preload" href="/fonts/b.woff2" as="font" type="font/woff2" crossorigin="anonymous">`,
		`<link rel="canonical" href="https://example.test/page">`,
		`<link rel="manifest" href="/app.webmanifest">`,
		`<link rel="stylesheet" href="/a.css" type="text/css">`,
	} {
		if strings.Count(head, want) != 1 {
			t.Errorf("the head has %d of %s:\n%s", strings.Count(head, want), want, head)
		}
	}
	for _, rel := range []string{`rel="canonical"`, `rel="manifest"`} {
		if n := strings.Count(head, rel); n != 1 {
			t.Errorf("the head has %d links with %s, want 1:\n%s", n, rel, head)
		}
	}
	if n := strings.Count(head, `href="/a.css"`); n != 1 {
		t.Errorf("the head has %d links of /a.css, want 1:\n%s", n, head)
	}
}

// orgRoute is a route of an app with a path variable as its first segment.
type orgRoute struct{}

func (orgRoute) Pattern() string          { return "GET /{org}/settings" }
func (orgRoute) Bind(*http.Request) error { return nil }

// TestREQ_RTE_21_HashedURLsBesideAppRoutes checks that an app can mount a
// route such as "GET /{org}/settings": the hashed URLs are no mux patterns
// that conflict with it (REQ-RTE-21).
func TestREQ_RTE_21_HashedURLsBesideAppRoutes(t *testing.T) {
	gx.SetStylesheet([]byte(".org-rule{color:red}"))
	t.Cleanup(func() { gx.SetStylesheet(nil) })
	page := gx.Page(func(*gx.Ctx, orgRoute) (struct{}, error) { return struct{}{}, nil },
		func(struct{}) gx.Node { return gx.El("h1", nil, gx.Text("Settings")) })
	app := gx.New(gx.Config{Adapter: &nfr04Adapter{}})
	app.Group("/", gx.Collect(page))
	if rec := fetch(app, "GET", "/acme/settings"); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Settings") {
		t.Fatalf("GET /acme/settings = %d", rec.Code)
	}
	for _, path := range []string{app.RuntimeURL("gx.js"), gx.AppStylesheetURL()} {
		if rec := fetch(app, "GET", path); rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Cache-Control"), "immutable") {
			t.Errorf("GET %s = %d, Cache-Control %q", path, rec.Code, rec.Header().Get("Cache-Control"))
		}
	}
}
