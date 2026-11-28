package main

import (
	"context"
	"fmt"
	"log"
	"time"

	"workflow-automation/internal/bootstrap"
	"workflow-automation/internal/codex"
	"workflow-automation/internal/config"
	"workflow-automation/internal/data/mysql"
	"workflow-automation/internal/server"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	db, err := mysql.Open(ctx, cfg.MySQLDSN)
	cancel()
	if err != nil {
		return fmt.Errorf("initialize MySQL: %w", err)
	}
	defer func() {
		if err := mysql.Close(db); err != nil {
			log.Printf("close MySQL connection pool: %v", err)
		}
	}()
	defer codex.CloseAll()
	if err := codex.LoadModels(); err != nil {
		log.Printf("load Codex models at startup failed: %v", err)
	} else {
		models, _ := codex.Models()
		log.Printf("loaded Codex models at startup: count=%d", len(models))
	}

	handler, err := bootstrap.NewHandler(db)
	if err != nil {
		return err
	}
	return server.Run(cfg.HTTPAddr, handler)
}
