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

type stubAuth struct {
	port.AuthStore
	user domain.User
}

func (s *stubAuth) GetUserByUsername(_ context.Context, username string) (domain.User, error) {
	if username == s.user.Username {
		return s.user, nil
	}
	return domain.User{}, domain.ErrNotFound
}

type stubHasher struct{ port.PasswordHasher }

func (stubHasher) Verify(password, hash string) (bool, error) {
	return "hash:"+password == hash, nil
}

func TestSubsonicAuthSupportsEncHexAndRejectsTokenAuth(t *testing.T) {
	h := (&Handler{
		AuthStore: &stubAuth{user: domain.User{ID: "u1", Username: "admin", PasswordHash: "hash:s3cr3t"}},
		Hasher:    stubHasher{},
	}).Routes()

	// Missing credentials -> error code 10.
	rec1 := httptest.NewRecorder()
	h.ServeHTTP(rec1, httptest.NewRequest(http.MethodGet, "/rest/ping?f=json", nil))
	if !strings.Contains(rec1.Body.String(), `"code":10`) {
		t.Fatalf("expected error code 10, got %s", rec1.Body.String())
	}

	// Token auth rejected with Argon2id hashes -> error code 40.
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "/rest/ping?u=admin&t=abc&s=xyz&f=json", nil))
	if !strings.Contains(rec2.Body.String(), `"code":40`) {
		t.Fatalf("expected error code 40 for token auth, got %s", rec2.Body.String())
	}

	// enc:<hex> ("s3cr3t" = 733363723374) -> ok.
	rec3 := httptest.NewRecorder()
	h.ServeHTTP(rec3, httptest.NewRequest(http.MethodGet, "/rest/ping?u=admin&p=enc:733363723374&f=json", nil))
	if !strings.Contains(rec3.Body.String(), `"status":"ok"`) {
		t.Fatalf("expected ok for enc: password, got %s", rec3.Body.String())
	}
}
