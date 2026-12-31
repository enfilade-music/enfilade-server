package subsonic

import (
	"encoding/json"
	"encoding/xml"
	"net/http"
	"sort"
	"strings"
	"unicode"

	"github.com/enfilade-music/enfilade-server/internal/port"
)

const (
	// APIVersion is the Subsonic API compatibility version advertised by this adapter.
	APIVersion = "1.16.1"
	// ServerType identifies this backend in OpenSubsonic responses.
	ServerType = "enfilade"
)

// Handler serves an optional Subsonic/OpenSubsonic compatibility layer over /rest/.
// It is disabled by default and never logs credentials or query tokens.
type Handler struct {
	Catalog  port.CatalogStore
	Playback port.PlaybackStore
	Version  string
}

// NewHandler returns an opt-in Subsonic HTTP mux covering read-only catalog discovery endpoints.
func (h *Handler) Routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /rest/ping", h.ping)
	mux.HandleFunc("GET /rest/ping.view", h.ping)
	mux.HandleFunc("GET /rest/getLicense", h.getLicense)
	mux.HandleFunc("GET /rest/getLicense.view", h.getLicense)
	mux.HandleFunc("GET /rest/getArtists", h.getArtists)
	mux.HandleFunc("GET /rest/getArtists.view", h.getArtists)
	mux.HandleFunc("GET /rest/getAlbum", h.getAlbum)
	mux.HandleFunc("GET /rest/getAlbum.view", h.getAlbum)
	mux.HandleFunc("GET /rest/getPlaylists", h.getPlaylists)
	mux.HandleFunc("GET /rest/getPlaylists.view", h.getPlaylists)
	return mux
}

type xmlResponse struct {
	XMLName       xml.Name    `xml:"subsonic-response"`
	Xmlns         string      `xml:"xmlns,attr"`
	Status        string      `xml:"status,attr"`
	Version       string      `xml:"version,attr"`
	Type          string      `xml:"type,attr"`
	ServerVersion string      `xml:"serverVersion,attr"`
	OpenSubsonic  bool        `xml:"openSubsonic,attr"`
	Error         *xmlError   `xml:"error,omitempty"`
	License       *xmlLicense `xml:"license,omitempty"`
	Artists       *xmlArtists `xml:"artists,omitempty"`
	Album         *xmlAlbum   `xml:"album,omitempty"`
	Playlists     *xmlPlaylists `xml:"playlists,omitempty"`
}

type xmlError struct {
	Code    int    `xml:"code,attr" json:"code"`
	Message string `xml:"message,attr" json:"message"`
}

type xmlLicense struct {
	Valid bool `xml:"valid,attr" json:"valid"`
}

type xmlArtists struct {
	IgnoredArticles string     `xml:"ignoredArticles,attr" json:"ignoredArticles"`
	Index           []xmlIndex `xml:"index" json:"index"`
}

type xmlIndex struct {
	Name   string      `xml:"name,attr" json:"name"`
	Artist []xmlArtist `xml:"artist" json:"artist"`
}

type xmlArtist struct {
	ID   string `xml:"id,attr" json:"id"`
	Name string `xml:"name,attr" json:"name"`
}

type xmlAlbum struct {
	ID        string    `xml:"id,attr" json:"id"`
	Name      string    `xml:"name,attr" json:"name"`
	Artist    string    `xml:"artist,attr,omitempty" json:"artist,omitempty"`
	SongCount int       `xml:"songCount,attr" json:"songCount"`
	Song      []xmlSong `xml:"song,omitempty" json:"song,omitempty"`
}

type xmlSong struct {
	ID       string `xml:"id,attr" json:"id"`
	Title    string `xml:"title,attr" json:"title"`
	Album    string `xml:"album,attr,omitempty" json:"album,omitempty"`
	Artist   string `xml:"artist,attr,omitempty" json:"artist,omitempty"`
	Track    int    `xml:"track,attr,omitempty" json:"track,omitempty"`
	Disc     int    `xml:"discNumber,attr,omitempty" json:"discNumber,omitempty"`
	Duration int64  `xml:"duration,attr" json:"duration"`
}

type xmlPlaylists struct {
	Playlist []xmlPlaylist `xml:"playlist" json:"playlist"`
}

type xmlPlaylist struct {
	ID        string `xml:"id,attr" json:"id"`
	Name      string `xml:"name,attr" json:"name"`
	SongCount int    `xml:"songCount,attr" json:"songCount"`
}

func (h *Handler) baseResponse() xmlResponse {
	ver := h.Version
	if ver == "" {
		ver = "0.1.0-dev"
	}
	return xmlResponse{
		Xmlns:         "http://subsonic.org/restapi",
		Status:        "ok",
		Version:       APIVersion,
		Type:          ServerType,
		ServerVersion: ver,
		OpenSubsonic:  true,
	}
}

func (h *Handler) write(w http.ResponseWriter, r *http.Request, resp xmlResponse) {
	if strings.EqualFold(r.URL.Query().Get("f"), "json") {
		payload := map[string]any{
			"status":        resp.Status,
			"version":       resp.Version,
			"type":          resp.Type,
			"serverVersion": resp.ServerVersion,
			"openSubsonic":  resp.OpenSubsonic,
		}
		if resp.Error != nil {
			payload["error"] = resp.Error
		}
		if resp.License != nil {
			payload["license"] = resp.License
		}
		if resp.Artists != nil {
			payload["artists"] = resp.Artists
		}
		if resp.Album != nil {
			payload["album"] = resp.Album
		}
		if resp.Playlists != nil {
			payload["playlists"] = resp.Playlists
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]any{"subsonic-response": payload})
		return
	}
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(xml.Header))
	_ = xml.NewEncoder(w).Encode(resp)
}

func (h *Handler) writeErr(w http.ResponseWriter, r *http.Request, code int, msg string) {
	resp := h.baseResponse()
	resp.Status = "failed"
	resp.Error = &xmlError{Code: code, Message: msg}
	h.write(w, r, resp)
}

func (h *Handler) ping(w http.ResponseWriter, r *http.Request) {
	h.write(w, r, h.baseResponse())
}

func (h *Handler) getLicense(w http.ResponseWriter, r *http.Request) {
	resp := h.baseResponse()
	resp.License = &xmlLicense{Valid: true}
	h.write(w, r, resp)
}

func sortKey(name string) string {
	trimmed := strings.TrimSpace(name)
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, "the ") {
		return strings.ToLower(trimmed[4:])
	}
	if strings.HasPrefix(lower, "a ") {
		return strings.ToLower(trimmed[2:])
	}
	return lower
}

func indexBucket(key string) (bucketOrder int, label string) {
	for _, r := range key {
		if unicode.IsDigit(r) {
			return 0, "#"
		}
		if r >= 'a' && r <= 'z' {
			return 1, strings.ToUpper(string(r))
		}
		return 2, strings.ToUpper(string(r))
	}
	return 2, "#"
}

func (h *Handler) getArtists(w http.ResponseWriter, r *http.Request) {
	if h.Catalog == nil {
		h.writeErr(w, r, 0, "catalog unavailable")
		return
	}
	page, err := h.Catalog.ListArtists(r.Context(), "", 500)
	if err != nil {
		h.writeErr(w, r, 0, "failed to load artists")
		return
	}

	type group struct {
		order int
		label string
		items []xmlArtist
	}
	groups := map[string]*group{}
	for _, a := range page.Items {
		key := sortKey(a.Name)
		order, label := indexBucket(key)
		g, ok := groups[label]
		if !ok {
			g = &group{order: order, label: label}
			groups[label] = g
		}
		g.items = append(g.items, xmlArtist{ID: a.ID, Name: a.Name})
	}

	ordered := make([]*group, 0, len(groups))
	for _, g := range groups {
		sort.Slice(g.items, func(i, j int) bool {
			return sortKey(g.items[i].Name) < sortKey(g.items[j].Name)
		})
		ordered = append(ordered, g)
	}
	sort.Slice(ordered, func(i, j int) bool {
		if ordered[i].order != ordered[j].order {
			return ordered[i].order < ordered[j].order
		}
		return ordered[i].label < ordered[j].label
	})

	indexes := make([]xmlIndex, 0, len(ordered))
	for _, g := range ordered {
		indexes = append(indexes, xmlIndex{Name: g.label, Artist: g.items})
	}

	resp := h.baseResponse()
	resp.Artists = &xmlArtists{
		IgnoredArticles: "The A",
		Index:           indexes,
	}
	h.write(w, r, resp)
}

func (h *Handler) getAlbum(w http.ResponseWriter, r *http.Request) {
	if h.Catalog == nil {
		h.writeErr(w, r, 0, "catalog unavailable")
		return
	}
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	if id == "" {
		h.writeErr(w, r, 10, "missing id parameter")
		return
	}
	al, tracks, err := h.Catalog.GetAlbumDetail(r.Context(), id)
	if err != nil {
		h.writeErr(w, r, 70, "album not found")
		return
	}
	songs := make([]xmlSong, 0, len(tracks))
	for _, t := range tracks {
		songs = append(songs, xmlSong{
			ID:       t.ID,
			Title:    t.Title,
			Album:    al.Title,
			Artist:   strings.Join(t.ArtistNames, ", "),
			Track:    t.TrackNumber,
			Disc:     t.DiscNumber,
			Duration: t.DurationMS / 1000,
		})
	}
	resp := h.baseResponse()
	resp.Album = &xmlAlbum{
		ID:        al.ID,
		Name:      al.Title,
		Artist:    al.ArtistName,
		SongCount: len(songs),
		Song:      songs,
	}
	h.write(w, r, resp)
}

func (h *Handler) getPlaylists(w http.ResponseWriter, r *http.Request) {
	if h.Playback == nil {
		resp := h.baseResponse()
		resp.Playlists = &xmlPlaylists{Playlist: []xmlPlaylist{}}
		h.write(w, r, resp)
		return
	}
	userID := strings.TrimSpace(r.URL.Query().Get("u"))
	items, err := h.Playback.ListPlaylists(r.Context(), userID)
	if err != nil {
		h.writeErr(w, r, 0, "failed to load playlists")
		return
	}
	out := make([]xmlPlaylist, 0, len(items))
	for _, p := range items {
		out = append(out, xmlPlaylist{
			ID:        p.ID,
			Name:      p.Name,
			SongCount: p.ItemCount,
		})
	}
	resp := h.baseResponse()
	resp.Playlists = &xmlPlaylists{Playlist: out}
	h.write(w, r, resp)
}
