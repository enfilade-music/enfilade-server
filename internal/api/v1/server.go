package v1

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/enfilade-music/enfilade-server/internal/api/subsonic"
	"github.com/enfilade-music/enfilade-server/internal/app"
	"github.com/enfilade-music/enfilade-server/internal/domain"
	"github.com/enfilade-music/enfilade-server/internal/infra/auth"
	"github.com/enfilade-music/enfilade-server/internal/infra/cache"
	"github.com/enfilade-music/enfilade-server/internal/infra/crypto"
	"github.com/enfilade-music/enfilade-server/internal/metadata"
	"github.com/enfilade-music/enfilade-server/internal/playback"
	"github.com/enfilade-music/enfilade-server/internal/port"
)

type ctxKey string

const requestIDKey ctxKey = "request_id"

// ServerOptions configures the v1 HTTP handler.
type ServerOptions struct {
	Version       string
	Logger        *slog.Logger
	CORSOrigins     []string
	SubsonicEnabled bool
	Readiness       port.ReadinessChecker
	AuthStore     port.AuthStore
	Hasher        port.PasswordHasher
	Limiter       *auth.RateLimiter
	CatalogStore  port.CatalogStore
	Scanner       *app.Scanner
	ArtworkCache  *cache.ArtworkCache
	SecretBox     *crypto.Box
	MusicBrainz   *metadata.MusicBrainzClient
	PlaybackStore port.PlaybackStore
	LastFM        *playback.LastFMClient
	StreamSigner  *playback.StreamTokenSigner
	Transcoder    port.Transcoder
	OpenLocal     func(root string) (port.StorageProvider, error)
	OpenProvider  func(loc domain.StorageLocation) (port.StorageProvider, error)
}

// NewHandler builds the HTTP router with middleware.
func NewHandler(opts ServerOptions) http.Handler {
	mux := http.NewServeMux()

	var authMiddleware func(http.Handler) http.Handler
	if opts.AuthStore != nil && opts.Hasher != nil {
		limiter := opts.Limiter
		if limiter == nil {
			limiter = auth.NewRateLimiter(10, time.Minute)
		}
		ah := &authHandler{store: opts.AuthStore, hasher: opts.Hasher, limiter: limiter}
		ah.register(mux)
		authMiddleware = ah.requireAuth
	}

	if opts.CatalogStore != nil && authMiddleware != nil {
		(&catalogHandler{
			store:        opts.CatalogStore,
			scanner:      opts.Scanner,
			artworkCache: opts.ArtworkCache,
			secretBox:    opts.SecretBox,
			musicBrainz:  opts.MusicBrainz,
			openProvider: opts.OpenProvider,
		}).register(mux, authMiddleware)
	}

	if opts.CatalogStore != nil && opts.PlaybackStore != nil && authMiddleware != nil {
		(&playbackHandler{
			catalog:      opts.CatalogStore,
			store:        opts.PlaybackStore,
			authStore:    opts.AuthStore,
			lastFM:       opts.LastFM,
			signer:       opts.StreamSigner,
			transcoder:   opts.Transcoder,
			openLocal:    opts.OpenLocal,
			openProvider: opts.OpenProvider,
		}).register(mux, authMiddleware)
	}

	mux.HandleFunc("GET /health/live", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"status": "ok"})
	})

	mux.HandleFunc("GET /health/ready", func(w http.ResponseWriter, r *http.Request) {
		if opts.Readiness != nil {
			if err := opts.Readiness.Ready(r.Context()); err != nil {
				writeProblem(w, r, ProblemDetails{
					Type:      "https://enfilade.org/errors/internal",
					Title:     "Server not ready",
					Status:    http.StatusServiceUnavailable,
					Detail:    "Database readiness check failed.",
					Code:      "STORAGE_UNAVAILABLE",
					Retryable: true,
				})
				return
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"status": "ok",
			"checks": map[string]string{"database": "ok"},
		})
	})

	if opts.SubsonicEnabled {
		mux.Handle("/rest/", (&subsonic.Handler{
			Catalog:      opts.CatalogStore,
			Playback:     opts.PlaybackStore,
			AuthStore:    opts.AuthStore,
			Hasher:       opts.Hasher,
			ArtworkCache: opts.ArtworkCache,
			OpenLocal:    opts.OpenLocal,
			OpenProvider: opts.OpenProvider,
			Version:      opts.Version,
		}).Routes())
	}

	mux.HandleFunc("GET /api/v1/server/info", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"name":         "enfilade-server",
			"version":      opts.Version,
			"api_versions": []string{"v1"},
			"features": map[string]bool{
				"transcoding": opts.Transcoder != nil,
				"subsonic":    opts.SubsonicEnabled,
				"musicbrainz": opts.MusicBrainz != nil,
			},
		})
	})

	var handler http.Handler = mux
	handler = corsMiddleware(opts.CORSOrigins, handler)
	handler = accessLogMiddleware(opts.Logger, handler)
	handler = requestIDMiddleware(handler)
	return handler
}

func corsMiddleware(allowedOrigins []string, next http.Handler) http.Handler {
	if len(allowedOrigins) == 0 {
		return next
	}
	allowAll := false
	allowed := make(map[string]struct{}, len(allowedOrigins))
	for _, raw := range allowedOrigins {
		o := strings.TrimSpace(raw)
		if o == "" {
			continue
		}
		if o == "*" {
			allowAll = true
			continue
		}
		allowed[o] = struct{}{}
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		matched := ""
		if origin != "" {
			if allowAll {
				matched = "*"
			} else if _, ok := allowed[origin]; ok {
				matched = origin
				w.Header().Add("Vary", "Origin")
			}
		}
		if matched != "" {
			w.Header().Set("Access-Control-Allow-Origin", matched)
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS, HEAD")
			w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, Range, X-Request-Id")
			w.Header().Set("Access-Control-Expose-Headers", "Accept-Ranges, Content-Length, Content-Range, ETag, X-Request-Id")
			w.Header().Set("Access-Control-Max-Age", "600")
		}
		if r.Method == http.MethodOptions && origin != "" && r.Header.Get("Access-Control-Request-Method") != "" {
			if matched != "" {
				w.WriteHeader(http.StatusNoContent)
			} else {
				w.WriteHeader(http.StatusForbidden)
			}
			return
		}
		next.ServeHTTP(w, r)
	})
}

func requestIDMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqID := r.Header.Get("X-Request-Id")
		if reqID == "" {
			if generated, err := domain.NewID(); err == nil {
				reqID = generated
			}
		}
		if reqID != "" {
			w.Header().Set("X-Request-Id", reqID)
			r = r.WithContext(context.WithValue(r.Context(), requestIDKey, reqID))
		}
		next.ServeHTTP(w, r)
	})
}

func requestIDFromContext(ctx context.Context) string {
	if v, ok := ctx.Value(requestIDKey).(string); ok {
		return v
	}
	return ""
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (s *statusRecorder) WriteHeader(code int) {
	s.status = code
	s.ResponseWriter.WriteHeader(code)
}

func accessLogMiddleware(logger *slog.Logger, next http.Handler) http.Handler {
	if logger == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		logger.Info("http request",
			"method", r.Method,
			"path", r.URL.Path,
			"status", rec.status,
			"duration_ms", time.Since(start).Milliseconds(),
			"request_id", requestIDFromContext(r.Context()),
		)
	})
}
