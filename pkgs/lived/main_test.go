package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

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

func TestActivityTrackerCountersAndIdle(t *testing.T) {
	now := int64(1_000_000)
	tr := NewActivityTracker("gallery")
	tr.nowFn = func() int64 { return now }
	tr.lastUpdateMs = now

	// Focus footclient for 10s active
	tr.ObserveFocus("footclient", "shell", "2", true, false)
	now += 10_000

	// Go idle for 5s (counts toward focus, not active)
	tr.ObserveIdle(true)
	now += 5_000

	// Switch to zen while waking up
	tr.ObserveIdle(false)
	tr.ObserveFocus("zen-alpha", "Docs", "1", true, false)
	now += 3_000

	// Simulate a 60s suspend gap where last heartbeat was 2s after switch
	tr.HandleSuspendGap(now, now+60_000)
	now += 60_000

	// Locked screen counts as idle even if inputIdle is false
	tr.ObserveFocus("zen-alpha", "Docs", "1", true, true)
	now += 4_000

	metrics := tr.MetricsText()
	checks := []string{
		`aqua_online{agent_id="gallery",state="idle"} 1`,
		`aqua_app_active_seconds_total{agent_id="gallery",app_id="footclient"} 10.000`,
		`aqua_app_focus_seconds_total{agent_id="gallery",app_id="footclient"} 15.000`,
		`aqua_app_active_seconds_total{agent_id="gallery",app_id="zen-alpha"} 3.000`,
		`aqua_app_focus_seconds_total{agent_id="gallery",app_id="zen-alpha"} 7.000`,
		`aqua_active_ms{agent_id="gallery",app_id="footclient"} 10000`,
		`aqua_focus_ms{agent_id="gallery",app_id="zen-alpha"} 7000`,
	}
	for _, want := range checks {
		if !strings.Contains(metrics, want) {
			t.Errorf("metrics missing %q\ngot:\n%s", want, metrics)
		}
	}
}

func TestActivityTrackerMediaAndEndpoints(t *testing.T) {
	now := int64(5_000)
	tr := NewActivityTracker("gallery")
	tr.nowFn = func() int64 { return now }
	tr.lastUpdateMs = now
	tr.ObserveFocus("mpv", "Movie", "3", true, false)
	tr.ObserveMedia(&MediaInfo{
		PlayerName: "spotify",
		Title:      "Line \"1\"\nNext",
		Artist:     "A\\B",
		Playing:    true,
	})
	now += 2_000

	srv := NewMetricsServer("127.0.0.1:0", tr)

	// /health
	rec := httptest.NewRecorder()
	srv.Handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ok":true`) {
		t.Fatalf("/health unexpected: %d %s", rec.Code, rec.Body.String())
	}

	// /current
	rec = httptest.NewRecorder()
	srv.Handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/current", nil))
	var cur CurrentState
	if err := json.Unmarshal(rec.Body.Bytes(), &cur); err != nil {
		t.Fatalf("/current invalid json: %v", err)
	}
	if cur.AppID != "mpv" || cur.Title != "Movie" || cur.Workspace != "3" || cur.IsIdle || cur.Media == nil || cur.Media.PlayerName != "spotify" {
		t.Fatalf("/current unexpected: %+v", cur)
	}

	// /metrics
	rec = httptest.NewRecorder()
	srv.Handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body := rec.Body.String()
	wantMedia := `aqua_media_playing{agent_id="gallery",player="spotify",title="Line \"1\"\nNext",artist="A\\B"} 1`
	if !strings.Contains(body, wantMedia) {
		t.Fatalf("/metrics missing escaped media line %q\ngot:\n%s", wantMedia, body)
	}
}

func TestFindFocusedLeafWorkspace(t *testing.T) {
	root := swayNode{
		Type: "root",
		Nodes: []swayNode{
			{
				Type: "output",
				Nodes: []swayNode{
					{
						Type: "workspace",
						Name: "4",
						Nodes: []swayNode{
							{
								Type:             "con",
								Focused:          true,
								Name:             "Secret Title",
								WindowProperties: &swayProps{Instance: "xterm"},
							},
						},
					},
				},
			},
		},
	}
	leaf, ws := findFocusedLeaf(&root, "")
	if leaf == nil || ws != "4" || leaf.rawAppID() != "xterm" {
		t.Fatalf("got leaf=%+v ws=%q", leaf, ws)
	}
}

func TestBuildSnapshotNeverLeaksTitle(t *testing.T) {
	snap := buildSnapshot(false, nil, SwaySnapshot{
		Workspace:    "い",
		App:          "zen",
		Activity:     "wandering the web",
		ScreenOn:     true,
		RawAppID:     "zen-alpha",
		RawWorkspace: "1",
		RawTitle:     "PRIVATE BANK ACCOUNT",
	}, false)
	raw, _ := json.Marshal(snap)
	if strings.Contains(string(raw), "PRIVATE BANK ACCOUNT") || strings.Contains(string(raw), "zen-alpha") {
		t.Fatalf("presence payload leaked private fields: %s", raw)
	}
}
