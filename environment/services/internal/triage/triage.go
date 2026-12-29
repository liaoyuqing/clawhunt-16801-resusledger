package triage

import (
	"net/http"

	"resusledger/internal/core"
)

// Register is the starter skeleton: every domain route answers 501 until the reference solution is applied.
func Register(mux *http.ServeMux, app *core.App) {
	nf := func(w http.ResponseWriter, r *http.Request) {
		core.WriteJSON(w, http.StatusNotImplemented, map[string]string{"error": "not_implemented"})
	}
	for _, p := range []string{"/triage/", "/allergy/", "/clock/", "/green/"} {
		mux.HandleFunc(p, nf)
	}
}
