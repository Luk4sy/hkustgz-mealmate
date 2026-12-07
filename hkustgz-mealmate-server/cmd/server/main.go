package main

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/agent"
	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/conversation"
	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/platform/httpserver"
	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/platform/store"
)

func main() {
	if err := run(); err != nil {
		slog.Error("server stopped", "error", err)
		os.Exit(1)
	}
}

func run() error {
	addr := os.Getenv("MEALMATE_HTTP_ADDR")
	if addr == "" {
		addr = "127.0.0.1:8080"
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	db, err := store.Open(ctx, os.Getenv("MEALMATE_DB_PATH"))
	if err != nil {
		return err
	}
	defer db.Close()
	execute := agent.Runner(agent.FixedReply)
	switch os.Getenv("MEALMATE_AGENT_MODE") {
	case "", "demo":
	case "menu":
		execute = agent.NewLocalMenu(db)
	case "deepseek":
		key, name := strings.TrimSpace(os.Getenv("DEEPSEEK_API_KEY")), strings.TrimSpace(os.Getenv("MEALMATE_MODEL"))
		if key == "" || name == "" {
			return errors.New("deepseek mode requires DEEPSEEK_API_KEY and MEALMATE_MODEL")
		}
		thinking := strings.TrimSpace(os.Getenv("MEALMATE_THINKING"))
		if thinking != "" && thinking != "disabled" && thinking != "enabled" {
			return errors.New("MEALMATE_THINKING must be enabled or disabled")
		}
		execute = agent.NewDeepSeekDialogue(db, key, name, thinking == "enabled")
	default:
		return errors.New("MEALMATE_AGENT_MODE must be demo, menu or deepseek")
	}
	handler := httpserver.NewHandlerWithRunner(db, execute)
	defer handler.Close()
	server := &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      45 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	defer listener.Close()
	if err := conversation.InterruptPending(ctx, db); err != nil {
		return err
	}
	result := make(chan error, 1)
	go func() { result <- server.Serve(listener) }()
	slog.Info("starting server", "addr", addr)
	select {
	case err := <-result:
		return err
	case <-ctx.Done():
		handler.Close()
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdown); err != nil {
			return err
		}
		if err := <-result; !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	}
}
