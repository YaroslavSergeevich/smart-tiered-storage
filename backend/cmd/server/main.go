package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"smart-tiered-storage/backend"
	"smart-tiered-storage/backend/internal/auth"
	"smart-tiered-storage/backend/internal/config"
	"smart-tiered-storage/backend/internal/handler"
	"smart-tiered-storage/backend/internal/httpx"
	"smart-tiered-storage/backend/internal/repository"
	"smart-tiered-storage/backend/internal/service"
	"smart-tiered-storage/internal/storage"
)

const readyPath = "/api/v1/ready"

func main() {
	if len(os.Args) == 2 && os.Args[1] == "healthcheck" {
		client := http.Client{Timeout: 2 * time.Second}
		response, err := client.Get("http://127.0.0.1:8080" + readyPath)
		if err != nil {
			os.Exit(1)
		}
		response.Body.Close()
		if response.StatusCode != http.StatusOK {
			os.Exit(1)
		}
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx); err != nil {
		log.Print(err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	address := url.URL{
		Scheme: "postgres", Host: net.JoinHostPort(cfg.DBHost, cfg.DBPort),
		User: url.UserPassword(cfg.DBUser, cfg.DBPassword),
		Path: "/" + cfg.DBName, RawQuery: "sslmode=disable",
	}
	dbCtx, cancel := context.WithTimeout(ctx, cfg.DBTimeout)
	pool, err := pgxpool.New(dbCtx, address.String())
	if err != nil {
		cancel()
		return errors.New("не удалось настроить PostgreSQL")
	}
	defer pool.Close()
	err = pool.Ping(dbCtx)
	cancel()
	if err != nil {
		return errors.New("не удалось подключиться к PostgreSQL")
	}

	bootstrapCtx, finishBootstrap := context.WithTimeout(ctx, cfg.DBTimeout+2*cfg.MinIOTimeout)
	buckets := make(map[string]storage.Bucket, 2)
	err = repository.Bootstrap(bootstrapCtx, pool, cfg, func() error {
		for _, item := range []struct {
			tier string
			cfg  config.Storage
		}{{"SSD", cfg.SSD}, {"HDD", cfg.HDD}} {
			bucket, err := storage.NewBucket(item.cfg.Endpoint, item.cfg.AccessKey, item.cfg.SecretKey, item.cfg.Bucket)
			if err == nil {
				bucketCtx, cancel := context.WithTimeout(bootstrapCtx, cfg.MinIOTimeout)
				err = bucket.Ensure(bucketCtx)
				cancel()
			}
			if err != nil {
				return fmt.Errorf("%s: %w", item.tier, err)
			}
			buckets[item.tier] = bucket
		}
		return nil
	})
	finishBootstrap()
	if err != nil {
		return err
	}

	accounts, err := service.NewAccounts(pool)
	if err != nil {
		return errors.New("не удалось инициализировать обработку паролей")
	}
	uploads := service.NewUploads(pool, buckets["SSD"], buckets["HDD"], cfg.MinIOTimeout)
	files := service.NewFiles(pool, buckets, cfg.DBTimeout, cfg.MinIOTimeout)
	server := &http.Server{
		Addr: ":8080", Handler: newRouter(accounts, service.NewFolders(pool), uploads, files, service.NewTrash(pool), auth.NewSession(cfg.JWTSecret), cfg),
		ReadHeaderTimeout: cfg.ReadHeaderTimeout,
		ReadTimeout:       cfg.ReadTimeout, WriteTimeout: cfg.WriteTimeout,
	}
	done := make(chan error, 1)
	go func() { done <- server.ListenAndServe() }()
	select {
	case err := <-done:
		if !errors.Is(err, http.ErrServerClosed) {
			return errors.New("не удалось запустить HTTP-сервер")
		}
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdownCtx); err != nil {
			return errors.New("не удалось штатно завершить HTTP-сервер")
		}
	}
	return nil
}

func newRouter(accounts *service.Accounts, folders *service.Folders, uploads *service.Uploads, files *service.Files, trash *service.Trash, tokens auth.Session, cfg config.Config) http.Handler {
	router := chi.NewRouter()
	router.NotFound(func(w http.ResponseWriter, _ *http.Request) {
		httpx.Error(w, http.StatusNotFound, "NOT_FOUND", "Маршрут не найден")
	})
	router.MethodNotAllowed(func(w http.ResponseWriter, r *http.Request) {
		var allowed []string
		for _, method := range []string{http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut,
			http.MethodPatch, http.MethodDelete, http.MethodOptions, http.MethodConnect, http.MethodTrace} {
			if router.Match(chi.NewRouteContext(), method, r.URL.Path) {
				allowed = append(allowed, method)
			}
		}
		w.Header().Set("Allow", strings.Join(allowed, ", "))
		httpx.Error(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "Метод не поддерживается")
	})
	router.Route("/api/v1", func(r chi.Router) {
		r.Get("/ready", func(w http.ResponseWriter, _ *http.Request) {
			httpx.Data(w, http.StatusOK, map[string]bool{"ready": true})
		})
		r.Get("/openapi.yaml", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/yaml")
			_, _ = io.WriteString(w, backend.OpenAPI)
		})
		handler.Routes(r, accounts, folders, uploads, files, trash, tokens, cfg.DBTimeout, cfg.DBTimeout+2*cfg.MinIOTimeout, cfg.ReadTimeout, cfg.WriteTimeout)
	})
	return router
}
