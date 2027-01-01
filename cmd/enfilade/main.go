package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	v1 "github.com/enfilade-music/enfilade-server/internal/api/v1"
	"github.com/enfilade-music/enfilade-server/internal/app"
	"github.com/enfilade-music/enfilade-server/internal/domain"
	"github.com/enfilade-music/enfilade-server/internal/infra/auth"
	"github.com/enfilade-music/enfilade-server/internal/infra/cache"
	"github.com/enfilade-music/enfilade-server/internal/infra/config"
	"github.com/enfilade-music/enfilade-server/internal/infra/crypto"
	"github.com/enfilade-music/enfilade-server/internal/infra/db/sqlite"
	"github.com/enfilade-music/enfilade-server/internal/infra/logging"
	"github.com/enfilade-music/enfilade-server/internal/metadata"
	"github.com/enfilade-music/enfilade-server/internal/metadata/ffprobe"
	"github.com/enfilade-music/enfilade-server/internal/playback"
	"github.com/enfilade-music/enfilade-server/internal/port"
	"github.com/enfilade-music/enfilade-server/internal/storage/factory"
	"github.com/enfilade-music/enfilade-server/internal/storage/local"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "enfilade-server: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	logger := logging.New(os.Stdout, cfg.LogLevel, cfg.LogFormat)
	logger.Info("starting enfilade-server",
		"version", cfg.Version,
		"listen_addr", cfg.ListenAddr,
		"db_path", cfg.DBPath,
	)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	db, err := sqlite.Open(ctx, cfg.DBPath)
	if err != nil {
		return err
	}
	defer func() {
		if cerr := db.Close(); cerr != nil {
			logger.Error("close database", "err", cerr)
		}
	}()

	if err := db.Migrate(ctx); err != nil {
		return err
	}
	logger.Info("database migrations applied")

	hasher := auth.NewArgon2idHasher()
	if cfg.AdminUsername != "" && cfg.AdminPassword != "" {
		count, err := db.CountUsers(ctx)
		if err != nil {
			return err
		}
		if count == 0 {
			id, err := domain.NewID()
			if err != nil {
				return err
			}
			hash, err := hasher.Hash(cfg.AdminPassword)
			if err != nil {
				return err
			}
			now := time.Now().UTC()
			if err := db.CreateUser(ctx, domain.User{
				ID:           id,
				Username:     cfg.AdminUsername,
				DisplayName:  cfg.AdminUsername,
				PasswordHash: hash,
				Role:         "admin",
				CreatedAt:    now,
				UpdatedAt:    now,
			}); err != nil {
				return err
			}
			logger.Info("bootstrapped initial admin account", "username", cfg.AdminUsername)
		}
	}

	artCache, err := cache.NewArtworkCache(cfg.CacheDir)
	if err != nil {
		return err
	}
	db.AttachArtworkCache(artCache)

	var secretBox *crypto.Box
	if cfg.MasterKey != "" || cfg.MasterKeyFile != "" {
		key, err := crypto.LoadMasterKey(cfg.MasterKey, cfg.MasterKeyFile)
		if err != nil {
			return err
		}
		secretBox, err = crypto.NewBox("k1", key)
		if err != nil {
			return err
		}
	}

	openLocal := func(root string) (port.StorageProvider, error) {
		return local.New(root)
	}
	openProvider := func(loc domain.StorageLocation) (port.StorageProvider, error) {
		return factory.Open(loc, secretBox)
	}
	scanner := &app.Scanner{
		Store:        db,
		Extractor:    ffprobe.New(),
		OpenLocal:    openLocal,
		OpenProvider: openProvider,
	}

	signer, err := playback.NewStreamTokenSigner(nil)
	if err != nil {
		return err
	}
	transcoder := playback.NewFFmpegTranscoder(2)

	var mbClient *metadata.MusicBrainzClient
	if cfg.MusicBrainzEnabled {
		mbClient = &metadata.MusicBrainzClient{}
	}

	var lastFMClient *playback.LastFMClient
	if cfg.LastFMAPIKey != "" && cfg.LastFMAPISecret != "" && cfg.LastFMSessionKey != "" {
		lastFMClient = &playback.LastFMClient{
			APIKey:     cfg.LastFMAPIKey,
			APISecret:  cfg.LastFMAPISecret,
			SessionKey: cfg.LastFMSessionKey,
		}
	}

	srv := &http.Server{
		Addr: cfg.ListenAddr,
		Handler: v1.NewHandler(v1.ServerOptions{
			Version:       cfg.Version,
			Logger:          logger,
			CORSOrigins:     cfg.CORSOrigins,
			SubsonicEnabled: cfg.SubsonicEnabled,
			Readiness:       db,
			AuthStore:     db,
			Hasher:        hasher,
			CatalogStore:  db,
			Scanner:       scanner,
			ArtworkCache:  artCache,
			SecretBox:     secretBox,
			MusicBrainz:   mbClient,
			PlaybackStore: db,
			LastFM:        lastFMClient,
			StreamSigner:  signer,
			Transcoder:    transcoder,
			OpenLocal:     openLocal,
			OpenProvider:  openProvider,
		}),
		ReadHeaderTimeout: 5 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		logger.Info("shutdown signal received")
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()
	return srv.Shutdown(shutdownCtx)
}
