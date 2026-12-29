package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"time"

	"resusledger/internal/core"
	"resusledger/internal/meds"
)

func main() {
	db, err := core.OpenDB()
	if err != nil {
		log.Fatalf("db: %v", err)
	}
	app := &core.App{DB: db, Service: "medsd"}
	core.StartRelay(context.Background(), db, "")
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		core.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "service": "medsd"})
	})
	meds.Register(mux, app)
	addr := os.Getenv("RESUS_LISTEN_ADDR")
	if addr == "" {
		addr = ":8082"
	}
	srv := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	log.Printf("medsd listening on %s", addr)
	if err := srv.ListenAndServe(); err != nil {
		log.Fatal(err)
	}
}
