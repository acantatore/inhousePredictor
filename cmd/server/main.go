package main

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"github.com/naranjax/inhousepredictor/internal/auth"
	"github.com/naranjax/inhousepredictor/internal/db"
	"github.com/naranjax/inhousepredictor/internal/forecast"
	"github.com/naranjax/inhousepredictor/internal/market"
	"github.com/naranjax/inhousepredictor/internal/migrate"
	"github.com/naranjax/inhousepredictor/internal/trade"
	"github.com/naranjax/inhousepredictor/internal/user"
	"github.com/naranjax/inhousepredictor/internal/ws"
)

func main() {
	ctx := context.Background()

	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	staging, err := loadStagingBundle()
	if err != nil {
		logger.Error("staging configuration invalid", "error", err)
		os.Exit(1)
	}

	pool, err := db.Connect(ctx)
	if err != nil {
		logger.Error("db connect failed", "error", err)
		os.Exit(1)
	}
	defer pool.Close()
	if err := migrate.Run(ctx, pool); err != nil {
		logger.Error("migration failed", "error", err)
		os.Exit(1)
	}

	jwtSecret := os.Getenv("JWT_SECRET")
	if jwtSecret == "" {
		logger.Error("JWT_SECRET not set")
		os.Exit(1)
	}

	// Dependency wiring
	hub := ws.NewHub()
	go hub.Run(ctx)

	userRepo := user.NewRepository(pool)
	userSvc := user.NewService(userRepo)
	userHandler := user.NewHandler(userSvc, jwtSecret, staging != nil)

	marketRepo := market.NewRepository(pool)
	payoutSvc := trade.NewPayoutService(pool)
	marketSvc := market.NewService(marketRepo, payoutSvc)
	marketHandler := market.NewHandler(marketSvc)

	forecastRepo := forecast.NewRepository(pool)
	forecastSvc := forecast.NewService(forecastRepo, marketRepo, logger)
	forecastHandler := forecast.NewHandler(forecastSvc)
	forecastWorker := forecast.NewWorker(forecastRepo, logger)
	go forecastWorker.Run(ctx)

	tradeRepo := trade.NewRepository(pool)
	tradeSvc := trade.NewService(tradeRepo, hub)
	tradeHandler := trade.NewHandler(tradeSvc)

	r := chi.NewRouter()
	r.Use(requestLogger(logger))
	r.Use(middleware.Recoverer)
	r.Use(middleware.RealIP)
	// Preserve root API routes for the existing backend/local development mode.
	// Bundled staging instead reserves /api and serves React routes at the root.
	if staging == nil {
		registerRoutes(r, jwtSecret, hub, userHandler, marketHandler, tradeHandler, forecastHandler)
	} else {
		r.Get("/", staging.serveSPA)
		r.Head("/", staging.serveSPA)
		r.Get("/*", staging.serveSPA)
		r.Head("/*", staging.serveSPA)
	}

	apiRouter := chi.NewRouter()
	registerRoutes(apiRouter, jwtSecret, hub, userHandler, marketHandler, tradeHandler, forecastHandler)
	r.Mount("/api", apiRouter)

	var handler http.Handler = r
	if staging != nil {
		handler = staging.protect(handler)
	}

	addr := ":8080"
	if p := os.Getenv("PORT"); p != "" {
		addr = ":" + p
	}
	if err := bootstrapAdmin(ctx, pool, os.Getenv("BOOTSTRAP_ADMIN_EMAIL")); err != nil {
		logger.Error("bootstrap admin failed", "error", err)
		os.Exit(1)
	}

	// Start settlement only after initialization succeeds, and stop it before
	// the database pool is closed during graceful shutdown.
	settlementCtx, stopSettlement := context.WithCancel(ctx)
	defer stopSettlement()
	settlementWorker := market.NewSettlementWorker(payoutSvc, logger, time.Minute)
	settlementDone := make(chan struct{})
	go func() {
		defer close(settlementDone)
		settlementWorker.Run(settlementCtx)
	}()

	server := &http.Server{Addr: addr, Handler: handler}
	go func() {
		logger.Info("server listening", "addr", addr)
		if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			logger.Error("server stopped unexpectedly", "error", err)
			os.Exit(1)
		}
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	<-sigCh
	stopSettlement()

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		logger.Error("graceful shutdown failed", "error", err)
		os.Exit(1)
	}
	hub.Shutdown()
	select {
	case <-settlementDone:
	case <-shutdownCtx.Done():
		logger.Error("settlement worker shutdown timed out", "error", shutdownCtx.Err())
		os.Exit(1)
	}
}

func registerRoutes(r chi.Router, jwtSecret string, hub *ws.Hub, userHandler *user.Handler, marketHandler *market.Handler, tradeHandler *trade.Handler, forecastHandler *forecast.Handler) {
	r.Post("/auth/register", userHandler.Register)
	r.Post("/auth/login", userHandler.Login)
	r.Get("/ws", ws.Handler(hub, jwtSecret, allowedOrigins()))

	r.Group(func(r chi.Router) {
		r.Use(auth.Middleware(jwtSecret))

		r.Get("/me", userHandler.Me)
		r.Get("/users", userHandler.List)

		r.Get("/markets", marketHandler.List)
		r.Get("/forecast-questions", forecastHandler.ListQuestions)
		r.Get("/forecast-questions/{id}", forecastHandler.GetQuestion)
		r.Get("/programs/{program}/risk", forecastHandler.ProgramView)
		r.With(auth.AdminOnly).Get("/admin/disputes", marketHandler.ListDisputes)
		r.Post("/markets", marketHandler.Create)
		r.Post("/forecast-questions", forecastHandler.CreateQuestion)
		r.Get("/markets/{id}", marketHandler.Get)
		r.Post("/markets/{id}/resolve", marketHandler.Resolve)
		r.Post("/markets/{id}/dispute", marketHandler.Dispute)
		r.With(auth.AdminOnly).Post("/markets/{id}/review-dispute", marketHandler.ReviewDispute)
		r.Post("/forecast-questions/{id}/forecasts", forecastHandler.SubmitForecast)
		r.Post("/forecast-questions/{id}/resolve", forecastHandler.ResolveQuestion)
		r.With(auth.AdminOnly).Post("/forecast-questions/{id}/external-signals", forecastHandler.CreateExternalSignal)

		r.Post("/markets/{id}/trade", tradeHandler.Trade)
		r.Get("/markets/{id}/trades", tradeHandler.MarketTrades)
		r.Get("/positions", tradeHandler.MyPositions)
	})
}
