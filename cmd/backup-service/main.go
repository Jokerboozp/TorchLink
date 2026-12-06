package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"github.com/jackc/pgx/v5"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"iot-platform/internal/backup"
	"iot-platform/internal/config"
)

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	envFile := flag.String("env-file", "", "load a KEY=VALUE configuration file (existing environment variables take precedence)")
	flag.Parse()
	if *envFile != "" {
		if err := config.LoadEnvFile(*envFile); err != nil {
			log.Error("load environment file", "error", err)
			os.Exit(1)
		}
	}
	// Secrets may come from NAME_FILE (Compose secrets), as for the platform.
	if err := config.ApplySecretFiles(); err != nil {
		log.Error("read secret files", "error", err)
		os.Exit(1)
	}
	service, err := backup.New(ctx, backup.Config{
		PostgresDSN: os.Getenv("IOT_POSTGRES_DSN"), BackupDir: env("IOT_BACKUP_DIR", "./data/backups"), BackupBucket: env("IOT_BACKUP_BUCKET", "iot-backups"),
		ObjectsDir:    os.Getenv("IOT_BACKUP_OBJECTS_DIR"),
		MinIOEndpoint: os.Getenv("IOT_MINIO_ENDPOINT"), MinIOAccessKey: os.Getenv("IOT_MINIO_ACCESS_KEY"), MinIOSecretKey: os.Getenv("IOT_MINIO_SECRET_KEY"), MinIOUseTLS: boolean("IOT_MINIO_USE_TLS"),
		ClickHouseURL:         os.Getenv("IOT_CLICKHOUSE_URL"),
		RestoreTargetDSN:      os.Getenv("IOT_BACKUP_RESTORE_TARGET_DSN"),
		BackupTimezone:        env("IOT_BACKUP_TIMEZONE", "Asia/Shanghai"),
		HarnessDataDir:        os.Getenv("IOT_BACKUP_HARNESS_DATA_DIR"),
		HarnessSnapshotURLs:   strings.FieldsFunc(os.Getenv("IOT_BACKUP_HARNESS_SNAPSHOT_URLS"), func(r rune) bool { return r == ',' || r == ';' || r == '\n' }),
		HarnessToken:          os.Getenv("IOT_AI_HARNESS_TOKEN"),
		RestoreHarnessDir:     os.Getenv("IOT_BACKUP_RESTORE_HARNESS_DIR"),
		RestoreObjectsDir:     os.Getenv("IOT_BACKUP_RESTORE_OBJECTS_DIR"),
		RestoreMinIOEndpoint:  os.Getenv("IOT_BACKUP_RESTORE_MINIO_ENDPOINT"),
		RestoreMinIOAccessKey: os.Getenv("IOT_BACKUP_RESTORE_MINIO_ACCESS_KEY"),
		RestoreMinIOSecretKey: os.Getenv("IOT_BACKUP_RESTORE_MINIO_SECRET_KEY"),
		RestoreMinIOUseTLS:    boolean("IOT_BACKUP_RESTORE_MINIO_USE_TLS"),
		RestoreDatabaseDSN:    os.Getenv("IOT_BACKUP_RESTORE_DATABASE_DSN"),
		PostgresToolsDir:      os.Getenv("IOT_BACKUP_POSTGRES_TOOLS_DIR"),
		OffsiteEndpoint:       os.Getenv("IOT_BACKUP_OFFSITE_ENDPOINT"),
		OffsiteBucket:         env("IOT_BACKUP_OFFSITE_BUCKET", "iot-backups"),
		OffsiteAccessKey:      os.Getenv("IOT_BACKUP_OFFSITE_ACCESS_KEY"),
		OffsiteSecretKey:      os.Getenv("IOT_BACKUP_OFFSITE_SECRET_KEY"),
		OffsiteRegion:         os.Getenv("IOT_BACKUP_OFFSITE_REGION"),
		OffsiteUseTLS:         boolean("IOT_BACKUP_OFFSITE_USE_TLS"),
	})
	if err != nil {
		log.Error("initialize backup service", "error", err)
		os.Exit(1)
	}
	defer service.Close()
	if boolean("IOT_BACKUP_ONCE") {
		kind := env("IOT_BACKUP_TYPE", "FULL")
		result, runErr := service.Run(ctx, kind)
		if runErr != nil {
			log.Error("one-shot backup failed", "type", kind, "error", runErr)
			os.Exit(1)
		}
		log.Info("one-shot backup completed", "type", kind, "id", result.ID)
		return
	}
	adminToken := env("IOT_BACKUP_ADMIN_TOKEN", "")
	// The token authorizes restores; a missing or published placeholder token
	// is refused unless the process is explicitly a development instance.
	if !boolean("IOT_DEV_MODE") && (len(adminToken) < 32 || strings.Contains(strings.ToLower(adminToken), "change-me")) {
		log.Error("IOT_BACKUP_ADMIN_TOKEN must be at least 32 characters and not a placeholder")
		os.Exit(1)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health/live", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "UP"})
	})
	mux.HandleFunc("GET /health/ready", func(w http.ResponseWriter, r *http.Request) {
		readyCtx, readyCancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer readyCancel()
		if readyErr := service.Ready(readyCtx); readyErr != nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_ = json.NewEncoder(w).Encode(map[string]string{"status": "DOWN", "error": readyErr.Error()})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "UP"})
	})
	mux.HandleFunc("GET /metrics", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4")
		_, _ = w.Write([]byte(service.Metrics()))
	})
	mux.HandleFunc("POST /backup", protected(adminToken, func(w http.ResponseWriter, r *http.Request) {
		result, runErr := service.Run(r.Context(), r.URL.Query().Get("type"))
		respond(w, result, runErr)
	}))
	mux.HandleFunc("POST /restore/drill", protected(adminToken, func(w http.ResponseWriter, r *http.Request) {
		result, runErr := service.Verify(r.Context(), r.URL.Query().Get("backupId"))
		respond(w, result, runErr)
	}))
	mux.HandleFunc("POST /restore", protected(adminToken, func(w http.ResponseWriter, r *http.Request) {
		result, restoreErr := service.Restore(r.Context(), r.URL.Query().Get("backupId"))
		if errors.Is(restoreErr, backup.ErrRestoreNotConfigured) || errors.Is(restoreErr, backup.ErrRestoreDatabaseNotConfigured) || errors.Is(restoreErr, backup.ErrRestoreTargetUnsafe) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusPreconditionFailed)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": restoreErr.Error()})
			return
		}
		respond(w, result, restoreErr)
	}))
	mux.HandleFunc("GET /backups", protected(adminToken, func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		result, listErr := service.ListTasks(r.Context(), query.Get("type"), query.Get("status"), intQuery(query.Get("limit"), 50), intQuery(query.Get("offset"), 0))
		respond(w, result, listErr)
	}))
	mux.HandleFunc("GET /backups/{id}", protected(adminToken, func(w http.ResponseWriter, r *http.Request) {
		result, getErr := service.GetTask(r.Context(), r.PathValue("id"))
		respond(w, result, getErr)
	}))
	mux.HandleFunc("DELETE /backups/{id}", protected(adminToken, func(w http.ResponseWriter, r *http.Request) {
		err := service.DeleteTask(r.Context(), r.PathValue("id"))
		status := http.StatusOK
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			status = http.StatusNotFound
		case errors.Is(err, backup.ErrTaskRunning), errors.Is(err, backup.ErrTaskReferenced):
			status = http.StatusConflict
		case err != nil:
			status = http.StatusInternalServerError
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		if err != nil {
			_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		} else {
			_ = json.NewEncoder(w).Encode(map[string]any{"deleted": true})
		}
	}))
	mux.HandleFunc("GET /backups/{id}/files", protected(adminToken, func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		limit := intQuery(query.Get("pageSize"), intQuery(query.Get("limit"), 20))
		offset := intQuery(query.Get("offset"), 0)
		if page := intQuery(query.Get("page"), 0); page > 0 {
			offset = (page - 1) * limit
		}
		result, listErr := service.ListArtifactsPage(r.Context(), r.PathValue("id"), limit, offset)
		respond(w, result, listErr)
	}))
	mux.HandleFunc("GET /backups/{id}/files/{filename}", protected(adminToken, func(w http.ResponseWriter, r *http.Request) {
		object, artifact, openErr := service.OpenArtifact(r.Context(), r.PathValue("id"), r.PathValue("filename"))
		if openErr != nil {
			respond(w, nil, openErr)
			return
		}
		defer object.Close()
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, artifact.Filename))
		w.Header().Set("X-Checksum-SHA256", artifact.SHA256)
		if artifact.Size >= 0 {
			w.Header().Set("Content-Length", strconv.FormatInt(artifact.Size, 10))
		}
		if _, copyErr := io.Copy(w, object); copyErr != nil {
			log.Error("backup artifact download failed", "backupId", r.PathValue("id"), "filename", artifact.Filename, "error", copyErr)
		}
	}))
	server := &http.Server{Addr: env("IOT_BACKUP_HTTP_ADDR", ":8090"), Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() {
		if listenErr := server.ListenAndServe(); listenErr != nil && listenErr != http.ErrServerClosed {
			log.Error("backup HTTP service failed", "error", listenErr)
			cancel()
		}
	}()
	if !strings.EqualFold(env("IOT_BACKUP_ENABLED", "true"), "false") {
		go dailyDeviceDataScheduler(ctx, service, log, env("IOT_BACKUP_TIME", "00:05"), env("IOT_BACKUP_TIMEZONE", "Asia/Shanghai"))
	}
	// Whole-database backups run daily at IOT_BACKUP_DATABASE_TIME (empty
	// disables them) and keep the newest IOT_BACKUP_DATABASE_KEEP.
	if clock := strings.TrimSpace(env("IOT_BACKUP_DATABASE_TIME", "01:30")); clock != "" && !strings.EqualFold(env("IOT_BACKUP_ENABLED", "true"), "false") {
		keep, _ := strconv.Atoi(env("IOT_BACKUP_DATABASE_KEEP", "7"))
		go dailyJob(ctx, log, clock, env("IOT_BACKUP_TIMEZONE", "Asia/Shanghai"), "whole-database backup", func(ctx context.Context, _ time.Time) error {
			result, err := service.Run(ctx, "DATABASE")
			if err != nil {
				return err
			}
			deleted, pruneErr := service.PruneDatabaseBackups(ctx, keep)
			log.Info("scheduled whole-database backup completed", "id", result.ID, "pruned", deleted)
			return pruneErr
		})
	}
	<-ctx.Done()
	shutdown, stop := context.WithTimeout(context.Background(), 10*time.Second)
	defer stop()
	_ = server.Shutdown(shutdown)
}

func dailyDeviceDataScheduler(ctx context.Context, service *backup.Service, log *slog.Logger, clock, timezone string) {
	location, err := time.LoadLocation(strings.TrimSpace(timezone))
	if err != nil {
		log.Warn("invalid backup timezone; using UTC", "timezone", timezone, "error", err)
		location = time.UTC
	}
	for {
		next, parseErr := nextDailyRun(time.Now().In(location), clock, location)
		if parseErr != nil {
			log.Error("invalid daily device-data backup time", "time", clock, "error", parseErr)
			clock = "00:05"
			continue
		}
		timer := time.NewTimer(time.Until(next))
		select {
		case <-ctx.Done():
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			return
		case <-timer.C:
			backupDay := next.AddDate(0, 0, -1)
			result, runErr := service.RunDaily(ctx, backupDay)
			if runErr != nil {
				log.Error("scheduled device-data backup failed", "type", "DEVICE_DAILY", "date", backupDay.Format("2006-01-02"), "error", runErr)
			} else {
				log.Info("scheduled device-data backup completed", "type", "DEVICE_DAILY", "date", backupDay.Format("2006-01-02"), "id", result.ID)
			}
		}
	}
}

// dailyJob runs fn every day at clock in timezone until ctx ends.
func dailyJob(ctx context.Context, log *slog.Logger, clock, timezone, name string, fn func(context.Context, time.Time) error) {
	location, err := time.LoadLocation(strings.TrimSpace(timezone))
	if err != nil {
		location = time.UTC
	}
	for {
		next, parseErr := nextDailyRun(time.Now().In(location), clock, location)
		if parseErr != nil {
			log.Error("invalid daily schedule time", "job", name, "time", clock, "error", parseErr)
			return
		}
		timer := time.NewTimer(time.Until(next))
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
			if runErr := fn(ctx, next); runErr != nil {
				log.Error("scheduled job failed", "job", name, "error", runErr)
			}
		}
	}
}

func nextDailyRun(now time.Time, clock string, location *time.Location) (time.Time, error) {
	parsed, err := time.ParseInLocation("15:04", strings.TrimSpace(clock), location)
	if err != nil {
		return time.Time{}, err
	}
	next := time.Date(now.Year(), now.Month(), now.Day(), parsed.Hour(), parsed.Minute(), 0, 0, location)
	if !next.After(now) {
		next = next.AddDate(0, 0, 1)
	}
	return next, nil
}
func protected(token string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next(w, r)
	}
}
func respond(w http.ResponseWriter, value any, err error) {
	w.Header().Set("Content-Type", "application/json")
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		return
	}
	_ = json.NewEncoder(w).Encode(value)
}
func env(name, fallback string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return fallback
}

func intQuery(value string, fallback int) int {
	parsed, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil {
		return fallback
	}
	return parsed
}

func boolean(name string) bool {
	value, _ := strconv.ParseBool(strings.TrimSpace(os.Getenv(name)))
	return value
}
