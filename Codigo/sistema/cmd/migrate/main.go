package main

import (
	"context"
	"log"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/carlinn1/tcc-sistema/internal/storage"
)

type migrateConfig struct {
	migURL        string
	migrationsDir string
	appRole       string
	appPass       string
	enforceStrong bool
}

func loadMigrateConfig() migrateConfig {
	migURL := strings.TrimSpace(os.Getenv("MIGRATION_DATABASE_URL"))
	if migURL == "" {
		migURL = strings.TrimSpace(os.Getenv("DATABASE_URL"))
	}
	if migURL == "" {
		log.Fatal("[migrate] MIGRATION_DATABASE_URL is required")
	}
	appPass := strings.TrimSpace(os.Getenv("APP_DB_PASSWORD"))
	enforceStrong := strings.EqualFold(envOrDefault("ENFORCE_STRONG_DB_PASSWORD", "true"), "true")
	if appPass == "" {
		log.Fatal("[migrate] APP_DB_PASSWORD is required (fail-closed)")
	}
	if enforceStrong && len(appPass) < 16 {
		log.Fatal("[migrate] APP_DB_PASSWORD must be at least 16 characters")
	}
	return migrateConfig{
		migURL:        migURL,
		migrationsDir: envOrDefault("MIGRATIONS_DIR", "migrations"),
		appRole:       envOrDefault("APP_DB_USER", "gdg_app_login"),
		appPass:       appPass,
		enforceStrong: enforceStrong,
	}
}

func main() {
	cfg := loadMigrateConfig()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	pool, err := pgxpool.New(ctx, cfg.migURL)
	if err != nil {
		log.Fatalf("[migrate] pgxpool.New failed: %v", err)
	}
	defer pool.Close()

	if err := pool.Ping(ctx); err != nil {
		log.Fatalf("[migrate] postgres ping failed: %v", err)
	}
	adapter, err := storage.NewPgxAdapter(pool)
	if err != nil {
		log.Fatalf("[migrate] pgx adapter failed: %v", err)
	}
	runMigrate(ctx, adapter, cfg)
}

func runMigrate(ctx context.Context, adapter *storage.PgxAdapter, cfg migrateConfig) {
	report, err := storage.RunMigrations(ctx, adapter, os.DirFS(cfg.migrationsDir))
	if err != nil {
		log.Fatalf("[migrate] run migrations failed: %v", err)
	}
	roleOpts := storage.AppRoleOptions{
		RoleName:      cfg.appRole,
		Password:      cfg.appPass,
		EnforceStrong: cfg.enforceStrong,
	}
	if err := storage.ConfigureAppRolePassword(ctx, adapter, roleOpts); err != nil {
		log.Fatalf("[migrate] configure runtime role failed: %v", err)
	}
	log.Printf("[migrate] completed (baselined=%d applied=%d skipped=%d role=%s)",
		len(report.Baselined), len(report.Applied), len(report.Skipped), cfg.appRole)
}

func envOrDefault(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}
