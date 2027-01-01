package main

import (
	"path/filepath"
	"testing"

	"github.com/enfilade-music/enfilade-server/internal/domain"
)

func TestFormatDestRelPath(t *testing.T) {
	got := FormatDestRelPath(domain.ExtractedMetadata{
		AlbumArtist: "Miles Davis",
		Artist:      "Miles Davis Quintet",
		Album:       "Kind of Blue",
		Title:       "So What",
		TrackNumber: 1,
		DiscNumber:  1,
	}, "/tmp/raw.flac")
	want := filepath.Join("Miles Davis", "Kind of Blue", "01 So What.flac")
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestFormatDestRelPathMultiDiscAndSanitize(t *testing.T) {
	got := FormatDestRelPath(domain.ExtractedMetadata{
		Artist:      "AC/DC",
		Album:       "Live: 1991?",
		Title:       "../Thunder/Struck*",
		TrackNumber: 4,
		DiscNumber:  2,
	}, "/tmp/track.mp3")
	want := filepath.Join("AC_DC", "Live_ 1991_", "2-04 _Thunder_Struck_.mp3")
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestFormatDestRelPathFallbacksAndM4pRejected(t *testing.T) {
	got := FormatDestRelPath(domain.ExtractedMetadata{}, "/tmp/Demo Song.m4a")
	want := filepath.Join("Unknown Artist", "Unknown Album", "Demo Song.m4a")
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	if IsAudioFile("protected.m4p") {
		t.Fatalf("expected .m4p to be excluded")
	}
	if !IsAudioFile("track.FLAC") {
		t.Fatalf("expected .FLAC to be supported")
	}
}

func TestParseRemoteDest(t *testing.T) {
	r, ok := ParseRemoteDest("root@music.example.com:/srv/music")
	if !ok || r.Host != "root@music.example.com" || r.Path != "/srv/music" {
		t.Fatalf("unexpected remote parse: %+v ok=%v", r, ok)
	}
	if _, ok := ParseRemoteDest("/Users/me/Music"); ok {
		t.Fatalf("local path should not parse as remote")
	}
	if _, ok := ParseRemoteDest("./music"); ok {
		t.Fatalf("relative local path should not parse as remote")
	}
}
