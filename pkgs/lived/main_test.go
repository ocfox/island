package main

import "testing"

func TestSanitizeApp(t *testing.T) {
	cases := []struct {
		raw      string
		wantApp  string
		wantDesc string
	}{
		{"", "", "resting on desktop"},
		{"zen-alpha", "zen", "wandering the web"},
		{"org.gnome.Nautilus", "files", "organizing files"},
		{"com.example.CustomLongApplicationName", "customlongapplic", "using customlongapplic"},
	}
	for _, tc := range cases {
		gotApp, gotDesc := sanitizeApp(tc.raw)
		if gotApp != tc.wantApp || gotDesc != tc.wantDesc {
			t.Errorf("sanitizeApp(%q) = (%q, %q), want (%q, %q)", tc.raw, gotApp, gotDesc, tc.wantApp, tc.wantDesc)
		}
	}
}

func TestExtractSpotifyTrackID(t *testing.T) {
	if got := extractSpotifyTrackID("spotify:track:12345"); got != "12345" {
		t.Fatalf("got %q, want 12345", got)
	}
	if got := extractSpotifyTrackID("/com/spotify/ad/notrack"); got != "" {
		t.Fatalf("got %q, want empty", got)
	}
}

func TestNormalizeSpotifyArt(t *testing.T) {
	got := normalizeSpotifyArt("https://open.spotify.com/image/abc")
	want := "https://i.scdn.co/image/abc"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}
