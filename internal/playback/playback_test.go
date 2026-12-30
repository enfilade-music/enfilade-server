package playback_test

import (
	"errors"
	"testing"
	"time"

	"github.com/enfilade-music/enfilade-server/internal/domain"
	"github.com/enfilade-music/enfilade-server/internal/playback"
)

func TestParseSingleRange(t *testing.T) {
	cases := []struct {
		header string
		size   int64
		wantS  int64
		wantE  int64
		nilRes bool
		err    bool
	}{
		{header: "", size: 100, nilRes: true},
		{header: "bytes=0-9", size: 100, wantS: 0, wantE: 9},
		{header: "bytes=50-", size: 100, wantS: 50, wantE: 99},
		{header: "bytes=-10", size: 100, wantS: 90, wantE: 99},
		{header: "bytes=-500", size: 100, wantS: 0, wantE: 99},
		{header: "bytes=100-", size: 100, err: true},
		{header: "bytes=20-10", size: 100, err: true},
		{header: "bytes=0-1,2-3", size: 100, err: true},
		{header: "items=0-5", size: 100, err: true},
	}

	for _, tc := range cases {
		rng, err := playback.ParseSingleRange(tc.header, tc.size)
		if tc.err {
			if !errors.Is(err, domain.ErrInvalidRange) {
				t.Errorf("%q: expected ErrInvalidRange, got %v", tc.header, err)
			}
			continue
		}
		if err != nil {
			t.Errorf("%q: unexpected error: %v", tc.header, err)
			continue
		}
		if tc.nilRes {
			if rng != nil {
				t.Errorf("%q: expected nil range, got %+v", tc.header, rng)
			}
			continue
		}
		if rng == nil || rng.Start != tc.wantS || rng.End != tc.wantE {
			t.Errorf("%q: got %+v, want [%d, %d]", tc.header, rng, tc.wantS, tc.wantE)
		}
	}
}

func TestStreamTokenSigner(t *testing.T) {
	signer, err := playback.NewStreamTokenSigner(nil)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	tok, _, err := signer.Issue("u1", "d1", "track-1", 15*time.Minute, now)
	if err != nil {
		t.Fatal(err)
	}

	uid, did, err := signer.Verify(tok, "track-1", now.Add(time.Minute))
	if err != nil || uid != "u1" || did != "d1" {
		t.Fatalf("unexpected verify result: uid=%q did=%q err=%v", uid, did, err)
	}
	if _, _, err := signer.Verify(tok, "track-2", now); err == nil {
		t.Fatal("expected track mismatch error")
	}
	if _, _, err := signer.Verify(tok, "track-1", now.Add(20*time.Minute)); err == nil {
		t.Fatal("expected expiration error")
	}
}
