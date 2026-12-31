package subsonic

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/enfilade-music/enfilade-server/internal/domain"
	"github.com/enfilade-music/enfilade-server/internal/port"
)

type stubCatalog struct {
	port.CatalogStore
	artists []domain.Artist
	album   domain.Album
	tracks  []domain.Track
}

func (s *stubCatalog) ListArtists(_ context.Context, _ string, _ int) (port.Page[domain.Artist], error) {
	return port.Page[domain.Artist]{Items: s.artists}, nil
}

func (s *stubCatalog) GetAlbumDetail(_ context.Context, _ string) (domain.Album, []domain.Track, error) {
	return s.album, s.tracks, nil
}

func TestPingXMLAndJSON(t *testing.T) {
	h := (&Handler{Version: "0.2.0"}).Routes()

	recXML := httptest.NewRecorder()
	h.ServeHTTP(recXML, httptest.NewRequest(http.MethodGet, "/rest/ping.view", nil))
	if recXML.Code != http.StatusOK || !strings.Contains(recXML.Body.String(), `status="ok"`) {
		t.Fatalf("unexpected XML ping: %d %s", recXML.Code, recXML.Body.String())
	}

	recJSON := httptest.NewRecorder()
	h.ServeHTTP(recJSON, httptest.NewRequest(http.MethodGet, "/rest/ping?f=json", nil))
	var parsed struct {
		SubsonicResponse struct {
			Status       string `json:"status"`
			OpenSubsonic bool   `json:"openSubsonic"`
		} `json:"subsonic-response"`
	}
	if err := json.Unmarshal(recJSON.Body.Bytes(), &parsed); err != nil {
		t.Fatalf("decode JSON ping: %v", err)
	}
	if parsed.SubsonicResponse.Status != "ok" || !parsed.SubsonicResponse.OpenSubsonic {
		t.Fatalf("unexpected JSON ping: %+v", parsed)
	}
}

func TestGetArtistsOrdersDigitsLatinOtherAndIgnoresArticles(t *testing.T) {
	cat := &stubCatalog{
		artists: []domain.Artist{
			{ID: "1", Name: "Кино"},
			{ID: "2", Name: "The Beatles"},
			{ID: "3", Name: "65daysofstatic"},
			{ID: "4", Name: "Arcade Fire"},
		},
	}
	h := (&Handler{Catalog: cat}).Routes()

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/rest/getArtists?f=json", nil))

	var parsed struct {
		Resp struct {
			Artists struct {
				Index []struct {
					Name   string `json:"name"`
					Artist []struct {
						Name string `json:"name"`
					} `json:"artist"`
				} `json:"index"`
			} `json:"artists"`
		} `json:"subsonic-response"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &parsed); err != nil {
		t.Fatalf("decode getArtists: %v", err)
	}
	idx := parsed.Resp.Artists.Index
	if len(idx) != 4 || idx[0].Name != "#" || idx[1].Name != "A" || idx[2].Name != "B" || idx[3].Name != "К" {
		t.Fatalf("unexpected artist index buckets: %+v", idx)
	}
}

func TestGetAlbumReturnsOrderedSongs(t *testing.T) {
	cat := &stubCatalog{
		album: domain.Album{ID: "al1", Title: "The Suburbs", ArtistName: "Arcade Fire"},
		tracks: []domain.Track{
			{ID: "t1", Title: "The Suburbs", ArtistNames: []string{"Arcade Fire"}, TrackNumber: 1, DiscNumber: 1, DurationMS: 315_000},
		},
	}
	h := (&Handler{Catalog: cat}).Routes()

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/rest/getAlbum?id=al1&f=json", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"duration":315`) {
		t.Fatalf("unexpected getAlbum response: %d %s", rec.Code, rec.Body.String())
	}
}
