package gx

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"

	"github.com/andybalholm/brotli"
)

// compressMin is the size below which an answer is not compressed: the
// frame of the encoding costs more than it saves.
const compressMin = 1024

// The levels of a compression on the fly and of a compression once at the
// start of the process.
const (
	brotliLive = 5
	brotliOnce = brotli.BestCompression
	gzipLive   = gzip.DefaultCompression
	gzipOnce   = gzip.BestCompression
)

// acceptedEncoding returns the encoding of an answer to the request: "br"
// when the client accepts brotli, else "gzip" when it accepts gzip, else "".
func acceptedEncoding(r *http.Request) string {
	br, gz := false, false
	for _, part := range strings.Split(r.Header.Get("Accept-Encoding"), ",") {
		name, params, _ := strings.Cut(strings.TrimSpace(part), ";")
		ok := true
		for _, p := range strings.Split(params, ";") {
			k, v, _ := strings.Cut(strings.TrimSpace(p), "=")
			if strings.EqualFold(k, "q") {
				if q, err := strconv.ParseFloat(v, 64); err == nil && q <= 0 {
					ok = false
				}
			}
		}
		switch strings.ToLower(strings.TrimSpace(name)) {
		case "br":
			br = ok
		case "gzip":
			gz = ok
		case "*":
			br = br || ok
		}
	}
	switch {
	case br:
		return "br"
	case gz:
		return "gzip"
	}
	return ""
}

// compressible reports whether an answer of the content type is text that
// compression makes smaller: HTML, server-sent events, JavaScript, CSS, JSON
// and SVG.
func compressible(contentType string) bool {
	ct := strings.ToLower(contentType)
	if i := strings.IndexByte(ct, ';'); i >= 0 {
		ct = ct[:i]
	}
	ct = strings.TrimSpace(ct)
	switch ct {
	case "text/html", "text/event-stream", "text/javascript", "application/javascript", "text/css", "image/svg+xml":
		return true
	}
	return ct == "application/json" || strings.HasSuffix(ct, "+json")
}

// addVary adds Accept-Encoding to the Vary header once.
func addVary(h http.Header) {
	for _, v := range h.Values("Vary") {
		for _, f := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(f), "Accept-Encoding") {
				return
			}
		}
	}
	h.Add("Vary", "Accept-Encoding")
}

// weakTag returns the weak form of an entity tag. A compressed answer has
// other bytes than the identity answer, so its tag must not be strong.
func weakTag(tag string) string {
	if tag == "" || strings.HasPrefix(tag, "W/") {
		return tag
	}
	return "W/" + tag
}

// tagMatches reports whether an If-None-Match value names the tag, with the
// weak comparison of RFC 9110.
func tagMatches(ifNoneMatch, tag string) bool {
	tag = strings.TrimPrefix(tag, "W/")
	for _, have := range strings.Split(ifNoneMatch, ",") {
		if have = strings.TrimPrefix(strings.TrimSpace(have), "W/"); have == tag || have == "*" {
			return true
		}
	}
	return false
}

var (
	brotliPool sync.Pool
	gzipPool   sync.Pool
)

// encoder is a compressor that a writer can flush.
type encoder interface {
	io.WriteCloser
	Flush() error
}

// newEncoder returns a pooled compressor for the encoding that writes to w.
func newEncoder(encoding string, w io.Writer) encoder {
	if encoding == "br" {
		if e, ok := brotliPool.Get().(*brotli.Writer); ok {
			e.Reset(w)
			return e
		}
		return brotli.NewWriterLevel(w, brotliLive)
	}
	if e, ok := gzipPool.Get().(*gzip.Writer); ok {
		e.Reset(w)
		return e
	}
	e, _ := gzip.NewWriterLevel(w, gzipLive)
	return e
}

// releaseEncoder puts a closed compressor back in its pool.
func releaseEncoder(e encoder) {
	switch t := e.(type) {
	case *brotli.Writer:
		brotliPool.Put(t)
	case *gzip.Writer:
		gzipPool.Put(t)
	}
}

// compressWriter compresses an answer on the fly. It holds the first bytes
// of the answer until it knows the size is at least compressMin, so a small
// answer goes out as it is. An event stream decides at its first flush: its
// size is not known, and each frame must reach the browser at once.
type compressWriter struct {
	w        http.ResponseWriter
	encoding string
	status   int
	decided  bool
	enc      encoder
	buf      []byte
}

// newCompressWriter returns a writer that compresses with the encoding the
// request accepts.
func newCompressWriter(w http.ResponseWriter, r *http.Request) *compressWriter {
	return &compressWriter{w: w, encoding: acceptedEncoding(r)}
}

func (c *compressWriter) Header() http.Header { return c.w.Header() }

// Unwrap gives http.ResponseController the writer of the server.
func (c *compressWriter) Unwrap() http.ResponseWriter { return c.w }

func (c *compressWriter) WriteHeader(status int) {
	if status >= 100 && status < 200 && status != http.StatusSwitchingProtocols {
		// An interim answer, such as the early hints, goes out now.
		c.w.WriteHeader(status)
		return
	}
	if c.status != 0 {
		return
	}
	c.status = status
	if !bodyAllowed(status) {
		c.decide(false)
	}
}

func (c *compressWriter) Write(p []byte) (int, error) {
	if c.status == 0 {
		c.status = http.StatusOK
	}
	if c.decided {
		if c.enc != nil {
			return c.enc.Write(p)
		}
		return c.w.Write(p)
	}
	c.buf = append(c.buf, p...)
	if len(c.buf) >= compressMin {
		if err := c.decide(true); err != nil {
			return 0, err
		}
	}
	return len(p), nil
}

// Flush sends the bytes so far. The compressor flushes first, so a frame of
// an event stream reaches the browser whole.
func (c *compressWriter) Flush() {
	if !c.decided {
		if c.status == 0 {
			c.status = http.StatusOK
		}
		stream := strings.HasPrefix(c.w.Header().Get("Content-Type"), "text/event-stream")
		_ = c.decide(stream || len(c.buf) >= compressMin)
	}
	if c.enc != nil {
		_ = c.enc.Flush()
	}
	_ = http.NewResponseController(c.w).Flush()
}

// decide writes the header, with the encoding when big is true and the
// answer can be compressed, and then the held bytes.
func (c *compressWriter) decide(big bool) error {
	c.decided = true
	h := c.w.Header()
	if compressible(h.Get("Content-Type")) && h.Get("Content-Encoding") == "" {
		addVary(h)
		if big && c.encoding != "" && c.status != http.StatusPartialContent && h.Get("Content-Range") == "" && bodyAllowed(c.status) {
			h.Set("Content-Encoding", c.encoding)
			h.Del("Content-Length")
			h.Del("Accept-Ranges")
			if tag := h.Get("ETag"); tag != "" {
				h.Set("ETag", weakTag(tag))
			}
			c.enc = newEncoder(c.encoding, c.w)
		}
	}
	if c.status == 0 {
		c.status = http.StatusOK
	}
	c.w.WriteHeader(c.status)
	if len(c.buf) == 0 {
		return nil
	}
	buf := c.buf
	c.buf = nil
	var err error
	if c.enc != nil {
		_, err = c.enc.Write(buf)
	} else {
		_, err = c.w.Write(buf)
	}
	return err
}

// finish writes what the writer holds and ends the compressed stream. The
// app calls it when the handler returns.
func (c *compressWriter) finish() {
	if !c.decided {
		if c.status == 0 && len(c.buf) == 0 {
			// The handler wrote nothing: the server answers 200 with no
			// body.
			return
		}
		_ = c.decide(len(c.buf) >= compressMin)
	}
	if c.enc != nil {
		_ = c.enc.Close()
		releaseEncoder(c.enc)
		c.enc = nil
	}
}

// bodyAllowed reports whether an answer of the status has a body.
func bodyAllowed(status int) bool {
	return status != http.StatusNoContent && status != http.StatusNotModified && (status < 100 || status >= 200)
}

// encodedFile holds the compressed forms of one embedded file. They are made
// once for the process, the first time a file of this tag is served or
// registered.
type encodedFile struct {
	once sync.Once
	br   []byte
	gz   []byte
}

var encodedFiles sync.Map

// encodingsOf returns the compressed forms of a file. The tag names the
// content, so two apps of one process share the work.
func encodingsOf(tag string, body []byte) *encodedFile {
	v, _ := encodedFiles.LoadOrStore(tag, &encodedFile{})
	e := v.(*encodedFile)
	e.once.Do(func() {
		if len(body) < compressMin {
			return
		}
		var b bytes.Buffer
		bw := brotli.NewWriterLevel(&b, brotliOnce)
		_, _ = bw.Write(body)
		_ = bw.Close()
		e.br = append([]byte(nil), b.Bytes()...)
		b.Reset()
		gw, _ := gzip.NewWriterLevel(&b, gzipOnce)
		_, _ = gw.Write(body)
		_ = gw.Close()
		e.gz = append([]byte(nil), b.Bytes()...)
	})
	return e
}

// serveFile writes an embedded file: its compressed form when the request
// accepts one and the app compresses, else the file. The tag is the strong
// entity tag of the file; an answer with a compressed form carries its weak
// form. The caller sets the Content-Type and the Cache-Control first. With
// conditional true, a request that names the tag gets 304.
func (a *App) serveFile(w http.ResponseWriter, r *http.Request, tag string, body []byte, conditional bool) {
	h := w.Header()
	out, encoding := body, ""
	if !a.noCompress && compressible(h.Get("Content-Type")) && len(body) >= compressMin {
		addVary(h)
		if encoding = acceptedEncoding(r); encoding != "" {
			e := encodingsOf(tag, body)
			if encoding == "br" {
				out = e.br
			} else {
				out = e.gz
			}
		}
	}
	if conditional {
		if encoding != "" {
			h.Set("ETag", weakTag(tag))
		} else {
			h.Set("ETag", tag)
		}
		if tagMatches(r.Header.Get("If-None-Match"), tag) {
			w.WriteHeader(http.StatusNotModified)
			return
		}
	}
	if encoding != "" {
		h.Set("Content-Encoding", encoding)
	}
	h.Set("Content-Length", strconv.Itoa(len(out)))
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	_, _ = w.Write(out)
}
