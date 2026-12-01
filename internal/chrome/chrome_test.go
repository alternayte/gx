package chrome_test

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/alternayte/gx/internal/chrome"
)

// TestREQ_AI_04_AxePin covers the vendored axe-core: the embedded file is
// the pinned release, so an audit needs no node and no download
// (REQ-AI-04).
func TestREQ_AI_04_AxePin(t *testing.T) {
	data, err := os.ReadFile("axe.min.js")
	if err != nil {
		t.Fatal(err)
	}
	if got := chrome.SumAxe(data); got != chrome.AxeSHA256 {
		t.Fatalf("axe.min.js has hash %s, want the pinned %s", got, chrome.AxeSHA256)
	}
	if !bytes.Contains(data[:200], []byte("axe v"+chrome.AxeVersion)) {
		t.Fatalf("axe.min.js is not version %s", chrome.AxeVersion)
	}
	if _, err := os.Stat("axe.LICENSE"); err != nil {
		t.Fatal("the axe-core licence is missing")
	}
}

// TestREQ_AI_11_AuditWaitsForTransitions covers the wait before axe: the
// text of the page starts a colour transition from a low-contrast grey to
// black on load, so an audit in the middle of it finds color-contrast. The
// audit waits for the transition and does not wait for the endless
// animation of the spinner.
func TestREQ_AI_11_AuditWaitsForTransitions(t *testing.T) {
	page := `<!doctype html><html lang="en"><head><title>t</title>
<style>@keyframes spin { to { transform: rotate(360deg) } } .spin { animation: spin 1s linear infinite; width: 1rem; height: 1rem }</style>
</head><body style="background:#fff">
<main><div class="spin"></div><p id="t" style="color:#eeeeee;transition:color 900ms linear">Text that fades in</p></main>
<script>const t = document.getElementById("t"); getComputedStyle(t).color; t.style.color = "#000000";</script>
</body></html>`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(page))
	}))
	defer srv.Close()
	var b chrome.Browser
	defer b.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	out, err := b.Audit(ctx, srv.URL, "main", chrome.AuditOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range out.Violations {
		if v.ID == "color-contrast" {
			t.Fatalf("axe measured the colour in the middle of the transition: %+v", v.Nodes)
		}
	}
}
