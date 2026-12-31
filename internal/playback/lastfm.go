package playback

import (
	"context"
	"crypto/md5" //nolint:gosec // Required by Last.fm API 2.0 signature spec.
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	// DefaultLastFMBaseURL is the canonical Last.fm 2.0 API endpoint.
	DefaultLastFMBaseURL = "https://ws.audioscrobbler.com/2.0/"
	// MaxLastFMBatchSize is the maximum tracks accepted per track.scrobble request.
	MaxLastFMBatchSize = 50
	// MinScrobbleDurationMS matches Last.fm's 30-second minimum track length.
	MinScrobbleDurationMS = 30_000
	// MaxScrobbleThresholdMS matches Last.fm's 4-minute maximum play threshold.
	MaxScrobbleThresholdMS = 240_000
)

// ScrobbleTrack represents a single track play ready for Last.fm submission.
type ScrobbleTrack struct {
	Artist     string
	Track      string
	Album      string
	DurationMS int64
	Timestamp  time.Time
}

// ScrobbleResult reports accepted/ignored counts returned by Last.fm.
type ScrobbleResult struct {
	Accepted int
	Ignored  int
}

// LastFMClient is an opt-in HTTP client for Last.fm 2.0 scrobbling.
// Zero outbound requests occur unless Scrobble is explicitly called with valid credentials.
type LastFMClient struct {
	APIKey     string
	APISecret  string
	SessionKey string
	BaseURL    string
	HTTPClient *http.Client
}

// IsScrobbleEligible checks whether a playback event satisfies Last.fm's official rules:
// duration >= 30s and played >= min(duration/2, 4 minutes), or completed.
func IsScrobbleEligible(playedMS, durationMS int64, completed bool) bool {
	if durationMS < MinScrobbleDurationMS {
		return false
	}
	if completed {
		return true
	}
	threshold := durationMS / 2
	if threshold > MaxScrobbleThresholdMS {
		threshold = MaxScrobbleThresholdMS
	}
	return playedMS >= threshold
}

// SignLastFMParams computes the Last.fm 2.0 api_sig (MD5 of sorted key+value pairs + api_secret).
// Excludes "format" and "callback" per Last.fm documentation.
func SignLastFMParams(params map[string]string, apiSecret string) string {
	keys := make([]string, 0, len(params))
	for k := range params {
		if k == "format" || k == "callback" || k == "api_sig" {
			continue
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var b strings.Builder
	for _, k := range keys {
		b.WriteString(k)
		b.WriteString(params[k])
	}
	b.WriteString(apiSecret)
	sum := md5.Sum([]byte(b.String())) //nolint:gosec // Required by Last.fm API 2.0 signature spec.
	return hex.EncodeToString(sum[:])
}

// Scrobble submits up to 50 tracks in a single signed track.scrobble request.
// Credentials are never included in returned errors.
func (c *LastFMClient) Scrobble(ctx context.Context, tracks []ScrobbleTrack) (ScrobbleResult, error) {
	if c == nil || strings.TrimSpace(c.APIKey) == "" || strings.TrimSpace(c.APISecret) == "" || strings.TrimSpace(c.SessionKey) == "" {
		return ScrobbleResult{}, fmt.Errorf("last.fm credentials are required")
	}
	if len(tracks) == 0 {
		return ScrobbleResult{}, nil
	}
	if len(tracks) > MaxLastFMBatchSize {
		return ScrobbleResult{}, fmt.Errorf("last.fm batch exceeds max size %d", MaxLastFMBatchSize)
	}

	params := map[string]string{
		"method":  "track.scrobble",
		"api_key": c.APIKey,
		"sk":      c.SessionKey,
		"format":  "json",
	}
	for i, tr := range tracks {
		idx := strconv.Itoa(i)
		params["artist["+idx+"]"] = tr.Artist
		params["track["+idx+"]"] = tr.Track
		params["timestamp["+idx+"]"] = strconv.FormatInt(tr.Timestamp.UTC().Unix(), 10)
		if tr.Album != "" {
			params["album["+idx+"]"] = tr.Album
		}
		if tr.DurationMS > 0 {
			params["duration["+idx+"]"] = strconv.FormatInt(tr.DurationMS/1000, 10)
		}
	}
	params["api_sig"] = SignLastFMParams(params, c.APISecret)

	form := url.Values{}
	for k, v := range params {
		form.Set(k, v)
	}

	endpoint := c.BaseURL
	if strings.TrimSpace(endpoint) == "" {
		endpoint = DefaultLastFMBaseURL
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return ScrobbleResult{}, fmt.Errorf("build last.fm request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	httpClient := c.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 15 * time.Second}
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return ScrobbleResult{}, fmt.Errorf("last.fm request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return ScrobbleResult{}, fmt.Errorf("read last.fm response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return ScrobbleResult{}, fmt.Errorf("last.fm returned HTTP %d", resp.StatusCode)
	}

	var parsed struct {
		Error    int    `json:"error"`
		Message  string `json:"message"`
		Scrobble struct {
			Attr struct {
				Accepted int `json:"accepted"`
				Ignored  int `json:"ignored"`
			} `json:"@attr"`
		} `json:"scrobbles"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return ScrobbleResult{}, fmt.Errorf("decode last.fm response: %w", err)
	}
	if parsed.Error != 0 {
		return ScrobbleResult{}, fmt.Errorf("last.fm error %d: %s", parsed.Error, parsed.Message)
	}
	return ScrobbleResult{
		Accepted: parsed.Scrobble.Attr.Accepted,
		Ignored:  parsed.Scrobble.Attr.Ignored,
	}, nil
}
