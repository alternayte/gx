package gx_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/alternayte/gx"
)

type tamperRoute struct{ Qty int }

func (tamperRoute) Pattern() string { return "POST /tamper" }

func (in *tamperRoute) Bind(r *http.Request) error {
	var m map[string]int
	if err := json.NewDecoder(r.Body).Decode(&m); err != nil {
		return err
	}
	in.Qty = m["qty"]
	return nil
}

func (in *tamperRoute) Rules() gx.Rules {
	return gx.Rules{gx.Field(&in.Qty, gx.Min(1), gx.Max(5))}
}

// TestSI_13_TamperedSignal checks a signal-bound field that fails its rules
// answers a field error (SI-13): an error toast through the adapter with
// status 200 and the Gx-Error header, the wire of a handler error, so the
// runtime puts optimistic signals back (REQ-ACT-18).
func TestSI_13_TamperedSignal(t *testing.T) {
	a := &fakeAdapter{}
	h := gx.Action(func(c *gx.Ctx, in tamperRoute) error { return nil })
	app := gx.New(gx.Config{Adapter: a})
	app.Group("/", gx.Collect(h))

	post := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/tamper", strings.NewReader(body))
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		rec := httptest.NewRecorder()
		app.ServeHTTP(rec, req)
		return rec
	}
	rec := post(`{"qty":99}`)
	if rec.Code != http.StatusOK || rec.Header().Get("Gx-Error") != "1" || !a.responded || len(a.res.Patches) != 1 {
		t.Fatalf("tampered = %d, Gx-Error %q, adapter answer %v, want 200 with Gx-Error and one patch", rec.Code, rec.Header().Get("Gx-Error"), a.res)
	}
	toast, ok := a.res.Patches[0].(gx.ToastPatch)
	if !ok || toast.Kind != gx.ToastError || !strings.Contains(toast.Text, "at most 5") {
		t.Fatalf("tampered patch = %#v, want an error toast with the max message", a.res.Patches[0])
	}
	if rec := post(`{"qty":3}`); rec.Code != http.StatusNoContent {
		t.Fatalf("valid = %d, want 204", rec.Code)
	}
}
