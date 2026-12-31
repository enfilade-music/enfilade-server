package metadata

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	// DefaultMusicBrainzBaseURL is the canonical MusicBrainz WS/2 endpoint.
	DefaultMusicBrainzBaseURL = "https://musicbrainz.org/ws/2"
	// DefaultCoverArtBaseURL is the canonical Cover Art Archive endpoint.
	DefaultCoverArtBaseURL = "https://coverartarchive.org"
	// DefaultMusicBrainzUserAgent satisfies MusicBrainz API User-Agent requirements.
	DefaultMusicBrainzUserAgent = "enfilade-server/0.1.0 (https://github.com/enfilade-music/enfilade-server)"
	maxCoverArtBytes            = 5 << 20 // 5 MiB safety cap
)

// ReleaseMatch holds normalized release metadata returned by MusicBrainz WS/2.
type ReleaseMatch struct {
	MBID             string `json:"mbid"`
	ReleaseGroupMBID string `json:"release_group_mbid,omitempty"`
	Title            string `json:"title"`
	Artist           string `json:"artist"`
	Date             string `json:"date,omitempty"`
	Country          string `json:"country,omitempty"`
	Score            int    `json:"score"`
}

// MusicBrainzClient is an opt-in HTTP client for MusicBrainz and Cover Art Archive.
// Zero outbound requests are made unless LookupRelease or FetchCoverArt is explicitly called.
// LookupRelease enforces MusicBrainz's rate limit (~1 request/second) via MinInterval.
type MusicBrainzClient struct {
	BaseURL         string
	CoverArtBaseURL string
	UserAgent       string
	HTTPClient      *http.Client
	MinInterval     time.Duration // defaults to 1s if zero; set negative to disable in tests

	mu          sync.Mutex
	lastRequest time.Time
}

func (c *MusicBrainzClient) waitRateLimit(ctx context.Context) error {
	interval := c.MinInterval
	if interval == 0 {
		interval = time.Second
	}
	if interval < 0 {
		return nil
	}
	c.mu.Lock()
	now := time.Now()
	wait := interval - now.Sub(c.lastRequest)
	if c.lastRequest.IsZero() || wait <= 0 {
		c.lastRequest = now
		c.mu.Unlock()
		return nil
	}
	c.lastRequest = now.Add(wait)
	c.mu.Unlock()

	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (c *MusicBrainzClient) httpClient() *http.Client {
	if c.HTTPClient != nil {
		return c.HTTPClient
	}
	return &http.Client{Timeout: 15 * time.Second}
}

func (c *MusicBrainzClient) userAgent() string {
	if strings.TrimSpace(c.UserAgent) != "" {
		return c.UserAgent
	}
	return DefaultMusicBrainzUserAgent
}

// CoverArtURL builds the canonical Cover Art Archive front-500 image URL for a release MBID.
func (c *MusicBrainzClient) CoverArtURL(releaseMBID string) string {
	base := strings.TrimRight(c.CoverArtBaseURL, "/")
	if base == "" {
		base = DefaultCoverArtBaseURL
	}
	return fmt.Sprintf("%s/release/%s/front-500", base, url.PathEscape(strings.TrimSpace(releaseMBID)))
}

// ReleaseGroupCoverArtURL builds the Cover Art Archive front-500 URL for a release-group MBID.
func (c *MusicBrainzClient) ReleaseGroupCoverArtURL(releaseGroupMBID string) string {
	base := strings.TrimRight(c.CoverArtBaseURL, "/")
	if base == "" {
		base = DefaultCoverArtBaseURL
	}
	return fmt.Sprintf("%s/release-group/%s/front-500", base, url.PathEscape(strings.TrimSpace(releaseGroupMBID)))
}

// LookupRelease searches MusicBrainz WS/2 for matching releases by artist and album title.
func (c *MusicBrainzClient) LookupRelease(ctx context.Context, artist, album string, limit int) ([]ReleaseMatch, error) {
	artist = strings.TrimSpace(artist)
	album = strings.TrimSpace(album)
	if album == "" {
		return nil, fmt.Errorf("album title is required")
	}
	if limit <= 0 || limit > 25 {
		limit = 5
	}

	var parts []string
	parts = append(parts, fmt.Sprintf(`release:"%s"`, strings.ReplaceAll(album, `"`, `\"`)))
	if artist != "" {
		parts = append(parts, fmt.Sprintf(`artist:"%s"`, strings.ReplaceAll(artist, `"`, `\"`)))
	}

	base := strings.TrimRight(c.BaseURL, "/")
	if base == "" {
		base = DefaultMusicBrainzBaseURL
	}
	q := url.Values{}
	q.Set("query", strings.Join(parts, " AND "))
	q.Set("fmt", "json")
	q.Set("limit", fmt.Sprintf("%d", limit))

	var body []byte
	var lastStatus int
	for attempt := 0; attempt < 3; attempt++ {
		if err := c.waitRateLimit(ctx); err != nil {
			return nil, fmt.Errorf("musicbrainz rate limit wait: %w", err)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/release/?"+q.Encode(), nil)
		if err != nil {
			return nil, fmt.Errorf("build musicbrainz request: %w", err)
		}
		req.Header.Set("User-Agent", c.userAgent())
		req.Header.Set("Accept", "application/json")

		resp, err := c.httpClient().Do(req)
		if err != nil {
			return nil, fmt.Errorf("musicbrainz lookup failed: %w", err)
		}
		lastStatus = resp.StatusCode
		if resp.StatusCode == http.StatusServiceUnavailable || resp.StatusCode == http.StatusTooManyRequests {
			_ = resp.Body.Close()
			if attempt < 2 {
				delay := time.Duration(attempt+1) * 1500 * time.Millisecond
				timer := time.NewTimer(delay)
				select {
				case <-ctx.Done():
					timer.Stop()
					return nil, ctx.Err()
				case <-timer.C:
				}
				continue
			}
			return nil, fmt.Errorf("musicbrainz returned HTTP %d", lastStatus)
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			_ = resp.Body.Close()
			return nil, fmt.Errorf("musicbrainz returned HTTP %d", resp.StatusCode)
		}
		body, err = io.ReadAll(io.LimitReader(resp.Body, 2<<20))
		_ = resp.Body.Close()
		if err != nil {
			return nil, fmt.Errorf("read musicbrainz response: %w", err)
		}
		break
	}

	var parsed struct {
		Releases []struct {
			ID           string `json:"id"`
			Title        string `json:"title"`
			Date         string `json:"date"`
			Country      string `json:"country"`
			Score        int    `json:"score"`
			ReleaseGroup struct {
				ID string `json:"id"`
			} `json:"release-group"`
			ArtistCredit []struct {
				Name string `json:"name"`
			} `json:"artist-credit"`
		} `json:"releases"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("decode musicbrainz response: %w", err)
	}

	matches := make([]ReleaseMatch, 0, len(parsed.Releases))
	for _, rel := range parsed.Releases {
		var artists []string
		for _, ac := range rel.ArtistCredit {
			if ac.Name != "" {
				artists = append(artists, ac.Name)
			}
		}
		matches = append(matches, ReleaseMatch{
			MBID:             rel.ID,
			ReleaseGroupMBID: rel.ReleaseGroup.ID,
			Title:            rel.Title,
			Artist:           strings.Join(artists, ", "),
			Date:             rel.Date,
			Country:          rel.Country,
			Score:            rel.Score,
		})
	}
	return matches, nil
}

// FetchCoverArt downloads the front-500 cover image for a release MBID (capped at 5 MiB).
func (c *MusicBrainzClient) FetchCoverArt(ctx context.Context, releaseMBID string) ([]byte, string, error) {
	if strings.TrimSpace(releaseMBID) == "" {
		return nil, "", fmt.Errorf("release MBID is required")
	}
	return c.fetchImage(ctx, c.CoverArtURL(releaseMBID))
}

// FetchReleaseGroupCoverArt downloads the front-500 cover image for a release-group MBID.
func (c *MusicBrainzClient) FetchReleaseGroupCoverArt(ctx context.Context, releaseGroupMBID string) ([]byte, string, error) {
	if strings.TrimSpace(releaseGroupMBID) == "" {
		return nil, "", fmt.Errorf("release-group MBID is required")
	}
	return c.fetchImage(ctx, c.ReleaseGroupCoverArtURL(releaseGroupMBID))
}

func (c *MusicBrainzClient) fetchImage(ctx context.Context, imgURL string) ([]byte, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, imgURL, nil)
	if err != nil {
		return nil, "", fmt.Errorf("build cover art request: %w", err)
	}
	req.Header.Set("User-Agent", c.userAgent())

	resp, err := c.httpClient().Do(req)
	if err != nil {
		return nil, "", fmt.Errorf("cover art request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", fmt.Errorf("cover art archive returned HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxCoverArtBytes+1))
	if err != nil {
		return nil, "", fmt.Errorf("read cover art response: %w", err)
	}
	if len(data) > maxCoverArtBytes {
		return nil, "", fmt.Errorf("cover art exceeds %d bytes limit", maxCoverArtBytes)
	}
	ct := resp.Header.Get("Content-Type")
	if ct == "" {
		ct = "image/jpeg"
	}
	return data, ct, nil
}
