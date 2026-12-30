package s3_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/enfilade-music/enfilade-server/internal/storage/contract"
	"github.com/enfilade-music/enfilade-server/internal/storage/s3"
)

func TestS3ProviderContractAndSigV4(t *testing.T) {
	files := map[string][]byte{
		"Artist/Album/01.flac": []byte("0123456789abcdef-s3-a"),
		"02.m4a":               []byte("fedcba9876543210-s3-b"),
	}
	keys := make([]string, 0, len(files))
	for k := range files {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 ") {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if r.URL.Query().Get("list-type") == "2" {
			offset := 0
			if tok := r.URL.Query().Get("continuation-token"); tok != "" {
				offset, _ = strconv.Atoi(tok)
			}
			limit := len(keys)
			if mk := r.URL.Query().Get("max-keys"); mk != "" {
				if n, err := strconv.Atoi(mk); err == nil && n > 0 {
					limit = n
				}
			}
			end := offset + limit
			truncated := false
			nextTok := ""
			if end < len(keys) {
				truncated = true
				nextTok = strconv.Itoa(end)
			} else {
				end = len(keys)
			}
			var b strings.Builder
			b.WriteString(`<ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/">`)
			b.WriteString(fmt.Sprintf(`<IsTruncated>%t</IsTruncated>`, truncated))
			if nextTok != "" {
				b.WriteString(fmt.Sprintf(`<NextContinuationToken>%s</NextContinuationToken>`, nextTok))
			}
			for _, k := range keys[offset:end] {
				b.WriteString(fmt.Sprintf(`<Contents><Key>%s</Key><Size>%d</Size><ETag>"etag-%d"</ETag></Contents>`, k, len(files[k]), len(files[k])))
			}
			b.WriteString(`</ListBucketResult>`)
			w.Header().Set("Content-Type", "application/xml")
			_, _ = fmt.Fprint(w, b.String())
			return
		}

		objKey := strings.TrimPrefix(r.URL.Path, "/music/")
		data, ok := files[objKey]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.Method == http.MethodHead {
			w.Header().Set("Content-Length", strconv.Itoa(len(data)))
			w.Header().Set("ETag", fmt.Sprintf(`"etag-%d"`, len(data)))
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

	p, err := s3.New(s3.Config{
		Endpoint:  srv.URL,
		Bucket:    "music",
		Region:    "us-east-1",
		AccessKey: "test-ak",
		SecretKey: "test-sk",
		PathStyle: true,
	})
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
