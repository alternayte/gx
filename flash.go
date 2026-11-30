package gx

import (
	"bytes"
	"context"
	"crypto/hmac"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// A toast that a handler queues with a redirect shows on the next page
// (REQ-ACT-01). The redirect is a full load, so the toast travels in a short
// cookie that the next page reads one time.
const (
	// flashCookie is the name of the cookie.
	flashCookie = "gx_flash"
	// flashDomain is the first part of the signature, so a signature of
	// a room is not valid for a flash.
	flashDomain = "gx.flash"
	// flashLife is the life of the cookie, in the browser and on the
	// server.
	flashLife = 10 * time.Second
	// flashMax is the largest cookie value. A browser keeps a cookie of
	// 4096 bytes with its name and attributes.
	flashMax = 3584
)

// flash moves the toasts of an answer with a redirect into the flash cookie
// and returns the answer without them: the old page does not show a toast
// that the load then removes. An answer with no redirect or no toast is
// returned as it is. When the toasts are too large for one cookie, the
// first toasts that fit go.
func flash(w http.ResponseWriter, r *http.Request, res *Response) *Response {
	redirect := false
	var toasts []ToastPatch
	rest := make([]Patch, 0, len(res.Patches))
	for _, p := range res.Patches {
		switch t := p.(type) {
		case ToastPatch:
			toasts = append(toasts, t)
			continue
		case RedirectPatch:
			redirect = true
		}
		rest = append(rest, p)
	}
	if !redirect || len(toasts) == 0 {
		return res
	}
	for n := len(toasts); n > 0; n-- {
		value, err := flashValue(toasts[:n], time.Now().Add(flashLife))
		if err != nil || len(value) > flashMax {
			continue
		}
		http.SetCookie(w, &http.Cookie{
			Name:     flashCookie,
			Value:    value,
			Path:     "/",
			MaxAge:   int(flashLife / time.Second),
			HttpOnly: true,
			SameSite: http.SameSiteLaxMode,
			Secure:   r.TLS != nil,
		})
		break
	}
	out := *res
	out.Patches = rest
	return &out
}

// flashValue returns the cookie value of the toasts: the toasts as JSON, the
// time of the expiry and the signature of the server over both, each part
// in base64.
func flashValue(toasts []ToastPatch, expiry time.Time) (string, error) {
	data, err := json.Marshal(toasts)
	if err != nil {
		return "", err
	}
	unix := strconv.FormatInt(expiry.Unix(), 10)
	return base64.RawURLEncoding.EncodeToString(data) + "." + unix + "." + signRoom(flashDomain, unix, string(data)), nil
}

// flashToasts returns the toasts of a cookie value. A value that the server
// did not sign, or a value after its expiry, holds no toast.
func flashToasts(value string) []ToastPatch {
	parts := strings.Split(value, ".")
	if len(parts) != 3 {
		return nil
	}
	data, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil || !hmac.Equal([]byte(parts[2]), []byte(signRoom(flashDomain, parts[1], string(data)))) {
		return nil
	}
	unix, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || !time.Now().Before(time.Unix(unix, 0)) {
		return nil
	}
	var toasts []ToastPatch
	if json.Unmarshal(data, &toasts) != nil {
		return nil
	}
	return toasts
}

type flashKey struct{}

// pageFlash holds the toasts of the flash cookie of a page request. shown
// is true when FlashToasts rendered them: only then the answer clears the
// cookie.
type pageFlash struct {
	toasts []ToastPatch
	shown  bool
}

// withFlash reads the flash cookie of a request for a full page: a GET that
// is not a partial navigation, a prefetch or a widget. The request then
// carries the toasts for gx.Toaster.
func withFlash(r *http.Request) *http.Request {
	if r.Method != http.MethodGet || r.Header.Get("Gx-Nav") != "" || r.Header.Get("Gx-Prefetch") != "" || isWidgetRequest(r) {
		return r
	}
	c, err := r.Cookie(flashCookie)
	if err != nil {
		return r
	}
	return r.WithContext(context.WithValue(r.Context(), flashKey{}, &pageFlash{toasts: flashToasts(c.Value)}))
}

// flashOf returns the flash of a page request, or nil.
func flashOf(r *http.Request) *pageFlash {
	if r == nil {
		return nil
	}
	f, _ := r.Context().Value(flashKey{}).(*pageFlash)
	return f
}

// clearFlash clears the flash cookie after a page that showed it: the
// toasts show one time. A redirect of a middleware, an error page or a page
// with no gx.Toaster keeps the cookie for the next page.
func clearFlash(h http.Header, r *http.Request) {
	c := &http.Cookie{
		Name:     flashCookie,
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   r.TLS != nil,
	}
	h.Add("Set-Cookie", c.String())
}

// FlashToasts renders the toasts that a handler queued with the redirect to
// this page (REQ-ACT-01). gx.Toaster holds it; a toaster component of the
// app puts it inside its own region. It renders nothing on a page with no
// flash.
func FlashToasts() Node { return flashNode{} }

// failedToastTemplate returns the template of the error toast of a form
// submit that got no answer the runtime can apply, such as a network
// failure or a CSRF 403 (REQ-FRM-05). A page with a toaster and the adapter
// holds it in its head, rendered by the toast component of the app, and the
// runtime puts a copy into the toaster. The text is the message of the key
// "gx.form_failed" (REQ-FRM-10). With nav, for a page with a layout slot,
// the head holds the toast of a morph navigation with no answer too, with
// the key "gx.nav_failed" (REQ-RTE-12).
func failedToastTemplate(r *http.Request, nav bool) string {
	b := getBuffer()
	defer putBuffer(b)
	b.WriteString(`<template data-gx-toast-failed>`)
	renderNode(b, RenderToast(r, formFailedToast()), newRenderState(r))
	b.WriteString(`</template>`)
	if nav {
		b.WriteString(`<template data-gx-toast-nav>`)
		renderNode(b, RenderToast(r, navFailedToast()), newRenderState(r))
		b.WriteString(`</template>`)
	}
	return b.String()
}

// formFailedToast returns the toast that the runtime shows when a form submit
// gets no answer that it can apply (REQ-FRM-05).
func formFailedToast() ToastPatch {
	return ToastPatch{
		Text: Translate("gx.form_failed", "The form was not sent. Try again."),
		Kind: ToastError,
		ID:   "form-failed",
	}
}

// navFailedToast returns the toast that the runtime shows when a morph
// navigation gets no answer: the network failed (REQ-RTE-12).
func navFailedToast() ToastPatch {
	return ToastPatch{
		Text: Translate("gx.nav_failed", "The page did not load. Try again."),
		Kind: ToastError,
		ID:   "nav-failed",
	}
}

// flashNode renders the toasts of the flash of the request.
type flashNode struct{}

func (flashNode) node() {}

func (flashNode) render(b *bytes.Buffer, st *renderState) {
	if st == nil || st.stable {
		return
	}
	f := flashOf(st.request)
	if f == nil {
		return
	}
	f.shown = true
	for _, p := range f.toasts {
		renderNode(b, RenderToast(st.request, p), st)
	}
}
