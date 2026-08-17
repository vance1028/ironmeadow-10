package main

import (
	"log"
	"os"
	"time"

	"museum-authz/internal/api"
	"museum-authz/internal/orchestrator"
	"museum-authz/internal/store"
	"museum-authz/internal/tasks"
)

func main() {
	addr := envOr("MUSEUM_ADDR", ":47956")
	st := store.New()
	svc := orchestrator.NewService(st, orchestrator.Config{})
	sched := tasks.NewScheduler(svc, 30*time.Second)
	sched.Start()
	defer sched.Stop()

	server := api.NewServer(svc)
	log.Printf("museum image-authorization service listening on %s", addr)
	if err := server.ListenAndServe(addr); err != nil {
		log.Fatalf("server error: %v", err)
	}
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
