// Command node runs one node of the distributed database. Its behaviour
// (central, frag2 or frag3) is selected by environment variables only.
package main

import (
	"context"
	"log"
	"net"
	"net/http"
	"os/signal"
	"syscall"
	"time"

	"stadvdb-mco2/internal/api"
	"stadvdb-mco2/internal/config"
	"stadvdb-mco2/internal/db"
	"stadvdb-mco2/internal/eventlog"
	"stadvdb-mco2/internal/peer"
	"stadvdb-mco2/internal/recovery"
	"stadvdb-mco2/internal/replication"
	"stadvdb-mco2/internal/web"
	"stadvdb-mco2/migrations"
)

const (
	eventLogSize      = 500
	shutdownLimit     = 5 * time.Second
	publicReadLimit   = 5 * time.Second
	publicWriteLimit  = 30 * time.Second
	publicIdleLimit   = 60 * time.Second
	publicHeaderBytes = 8 << 10
)

func shutdownWith(ctx context.Context, server *http.Server) {
	<-ctx.Done()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownLimit)
	defer cancel()
	server.Shutdown(shutdownCtx)
}

func servePublic(ctx context.Context, address string, handler http.Handler) error {
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return err
	}
	server := &http.Server{
		Handler: handler, ReadHeaderTimeout: publicReadLimit, ReadTimeout: publicReadLimit,
		WriteTimeout: publicWriteLimit, IdleTimeout: publicIdleLimit,
		MaxHeaderBytes: publicHeaderBytes,
	}
	go shutdownWith(ctx, server)
	go func() {
		if err := server.Serve(listener); err != http.ErrServerClosed {
			log.Fatal(err)
		}
	}()
	return nil
}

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

	events, err := eventlog.NewLog(cfg.NodeID, eventLogSize)
	if err != nil {
		log.Fatal(err)
	}
	eventlog.SetDefault(events)

	tmpl, err := web.Templates()
	if err != nil {
		log.Fatal(err)
	}

	peerClient := peer.NewClient(cfg)
	apiSrv := api.New(cfg, database, tmpl, events).WithContext(ctx)
	sender := replication.NewSender(cfg, database, peerClient, apiSrv.Down, events)
	replication.SetDefaultSender(sender)
	go sender.Run(ctx)

	listener, err := net.Listen("tcp", cfg.ListenAddr)
	if err != nil {
		log.Fatal(err)
	}
	srv := &http.Server{Handler: apiSrv.Handler()}
	go shutdownWith(ctx, srv)
	if cfg.PublicAddr != "" {
		if err := servePublic(ctx, cfg.PublicAddr, apiSrv.PublicHandler()); err != nil {
			log.Fatal(err)
		}
		events.Addf(eventlog.KindNode, "read-only public view listening on %s", cfg.PublicAddr)
	}
	go recovery.Recover(ctx, cfg, peerClient, events)

	events.Addf(eventlog.KindNode, "node %s (%s) started, listening on %s",
		cfg.NodeID, cfg.Role, cfg.ListenAddr)
	if err := srv.Serve(listener); err != http.ErrServerClosed {
		log.Fatal(err)
	}
}
