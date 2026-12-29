package main

import (
	"log"
	"net/http"
	"os"
	"time"

	"resusledger/internal/core"
	"resusledger/internal/cutover"
)

func main() {
	db, err := core.OpenDB()
	if err != nil {
		log.Fatalf("db: %v", err)
	}
	app := &core.App{DB: db, Service: "cutoverd"}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		core.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "service": "cutoverd"})
	})
	cutover.Register(mux, app)
	addr := os.Getenv("RESUS_LISTEN_ADDR")
	if addr == "" {
		addr = ":8083"
	}
	srv := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	log.Printf("cutoverd listening on %s", addr)
	if err := srv.ListenAndServe(); err != nil {
		log.Fatal(err)
	}
}
