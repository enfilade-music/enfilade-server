package webdav_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/enfilade-music/enfilade-server/internal/storage/contract"
	"github.com/enfilade-music/enfilade-server/internal/storage/webdav"
)

func TestWebDAVProviderContract(t *testing.T) {
	files := map[string][]byte{
		"Artist/Album/01.flac": []byte("0123456789abcdef-webdav-a"),
		"02.m4a":               []byte("fedcba9876543210-webdav-b"),
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := strings.TrimPrefix(r.URL.Path, "/dav/")
		if r.Method == "PROPFIND" {
			w.Header().Set("Content-Type", "application/xml")
			w.WriteHeader(207)
			if r.Header.Get("Depth") == "0" {
				_, _ = fmt.Fprint(w, `<multistatus xmlns="DAV:"><response><href>/dav/</href><propstat><status>HTTP/1.1 200 OK</status><prop><resourcetype><collection/></resourcetype></prop></propstat></response></multistatus>`)
				return
			}
			var b strings.Builder
			b.WriteString(`<multistatus xmlns="DAV:">`)
			for k, data := range files {
				b.WriteString(fmt.Sprintf(`<response><href>/dav/%s</href><propstat><status>HTTP/1.1 200 OK</status><prop><getcontentlength>%d</getcontentlength><getcontenttype>audio/flac</getcontenttype></prop></propstat></response>`, k, len(data)))
			}
			b.WriteString(`</multistatus>`)
			_, _ = fmt.Fprint(w, b.String())
			return
		}
		data, ok := files[key]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.Method == http.MethodHead {
			w.Header().Set("Content-Length", strconv.Itoa(len(data)))
			w.Header().Set("Content-Type", "audio/flac")
			w.WriteHeader(http.StatusOK)
			return
		}
		if rng := r.Header.Get("Range"); rng != "" {
			spec := strings.TrimPrefix(rng, "bytes=")
			parts := strings.SplitN(spec, "-", 2)
			start, _ := strconv.Atoi(parts[0])
			end := len(data) - 1
			if parts[1] != "" {
				end, _ = strconv.Atoi(parts[1])
			}
			if start >= len(data) || end < start {
				w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
				return
			}
			if end >= len(data) {
				end = len(data) - 1
			}
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(data)))
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(data[start : end+1])
			return
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(data)))
		_, _ = w.Write(data)
	}))
	defer srv.Close()

	p, err := webdav.New(webdav.Config{BaseURL: srv.URL + "/dav", Username: "u", Password: "p"})
	if err != nil {
		t.Fatal(err)
	}
	contract.Run(t, contract.Fixture{
		Provider: p,
		KeyA:     "Artist/Album/01.flac",
		DataA:    files["Artist/Album/01.flac"],
		KeyB:     "02.m4a",
		DataB:    files["02.m4a"],
	})
}
