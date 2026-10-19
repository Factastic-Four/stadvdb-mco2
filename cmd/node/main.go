// Command node runs one node of the distributed database. Its behaviour
// (central, frag2 or frag3) is selected by environment variables only.
package main

import (
	"context"
	"log"
	"net/http"
	"os/signal"
	"syscall"
	"time"

	"stadvdb-mco2/internal/api"
	"stadvdb-mco2/internal/config"
	"stadvdb-mco2/internal/db"
	"stadvdb-mco2/internal/replication"
	"stadvdb-mco2/internal/web"
	"stadvdb-mco2/migrations"
)

func main() {
	cfg, err := config.FromEnv()
	if err != nil {
		log.Fatal(err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	database, err := db.Open(ctx, cfg.DatabaseDSN)
	if err != nil {
		log.Fatal(err)
	}
	defer database.Close()
	if err := db.Migrate(ctx, database, migrations.Files); err != nil {
		log.Fatal(err)
	}

	tmpl, err := web.Templates()
	if err != nil {
		log.Fatal(err)
	}
	go replication.RunSender(ctx, database)

	srv := &http.Server{Addr: cfg.ListenAddr, Handler: api.New(cfg, database, tmpl).Handler()}
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		srv.Shutdown(shutdownCtx)
	}()
	log.Printf("node %s (%s) listening on %s", cfg.NodeID, cfg.Role, cfg.ListenAddr)
	if err := srv.ListenAndServe(); err != http.ErrServerClosed {
		log.Fatal(err)
	}
}
