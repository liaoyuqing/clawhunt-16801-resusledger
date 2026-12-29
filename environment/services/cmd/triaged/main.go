package main

import (
	"log"
	"net/http"
	"os"
	"time"

	"resusledger/internal/core"
	"resusledger/internal/triage"
)

func main() {
	db, err := core.OpenDB()
	if err != nil {
		log.Fatalf("db: %v", err)
	}
	app := &core.App{DB: db, Service: "triaged"}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		core.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "service": "triaged"})
	})
	triage.Register(mux, app)
	addr := os.Getenv("RESUS_LISTEN_ADDR")
	if addr == "" {
		addr = ":8081"
	}
	srv := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	log.Printf("triaged listening on %s", addr)
	if err := srv.ListenAndServe(); err != nil {
		log.Fatal(err)
	}
}
