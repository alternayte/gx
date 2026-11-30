// Command adapterapp is the adapter contract app of the repo's e2e suite
// (REQ-ACT-09). The suite copies it to a temp module, generates it once and
// runs the one build under each adapter: ADAPTER=datastar or ADAPTER=htmx.
package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"strconv"

	"adapterapp/board"

	"github.com/alternayte/gx"
	"github.com/alternayte/gx/adapters/datastar"
	"github.com/alternayte/gx/adapters/htmx"
)

func main() {
	// Datastar evaluates its expressions at runtime, so its policy needs
	// 'unsafe-eval'. The htmx adapter runs under the strict policy (SI-11).
	adapter, policy := datastar.Adapter(), gx.CSPOptions{UnsafeEval: true}
	if os.Getenv("ADAPTER") == "htmx" {
		adapter, policy = htmx.Adapter(), gx.CSPOptions{}
	}
	app := gx.New(gx.Config{Adapter: adapter})
	app.Errors(board.NotFound, nil, board.ServerError)
	app.Group("/", board.Layout, gx.Nav(gx.MorphNavigation), board.Routes)
	app.Group("/", board.PlainLayout, gx.Nav(gx.MorphNavigation), board.PlainRoutes)
	mux := http.NewServeMux()
	mux.Handle("/", refuse(signedOut(gx.CSP(policy)(app))))
	// The suite changes the value of a topic key and publishes the key
	// from a goroutine with no request (REQ-ACT-22). The count is the
	// number of Publish calls of a burst.
	mux.HandleFunc("POST /publish/{key}", func(w http.ResponseWriter, r *http.Request) {
		key := r.PathValue("key")
		count, _ := strconv.Atoi(r.URL.Query().Get("count"))
		board.Bump(key)
		go func() {
			for i := 0; i < max(count, 1); i++ {
				if err := app.Publish(context.Background(), key); err != nil {
					log.Print(err)
				}
			}
		}()
		w.WriteHeader(http.StatusNoContent)
	})
	// The suite changes the value of the layout loader (issue 36).
	mux.HandleFunc("POST /flag/{value}", func(w http.ResponseWriter, r *http.Request) {
		board.SetFlag(r.PathValue("value"))
		w.WriteHeader(http.StatusNoContent)
	})
	// The number of calls of the form whose handler panics (issue 30).
	mux.HandleFunc("GET /booms", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(strconv.Itoa(board.Booms())))
	})
	// The number of calls of a counted handler (D-370).
	mux.HandleFunc("GET /counts/{name}", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(strconv.Itoa(board.Count(r.PathValue("name")))))
	})
	log.Fatal(http.ListenAndServe("127.0.0.1:"+os.Getenv("PORT"), mux))
}

// signedOut answers a write with a 303 to the sign-in page when the browser
// holds the cookie "signedout", as the middleware of an app does for an
// expired session. The answer is a page, not patches.
func signedOut(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := r.Cookie("signedout"); err == nil && r.Method != http.MethodGet {
			http.Redirect(w, r, "/signin", http.StatusSeeOther)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// refuse answers a write with the 403 of the CSRF check when the browser
// holds the cookie "refuse". The answer does not come from the adapter, as
// the answer of a failed CSRF check or of a proxy does not (REQ-ACT-10).
func refuse(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := r.Cookie("refuse"); err == nil && r.Method != http.MethodGet {
			http.Error(w, http.StatusText(http.StatusForbidden), http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}
