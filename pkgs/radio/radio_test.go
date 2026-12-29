package main

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"path/filepath"
	"testing"
)

func TestPickTelegramUserID(t *testing.T) {
	cases := []struct {
		id, sub, want string
	}{
		{"8373146477", "8923317764468911487", "8373146477"},
		{"null", "8923317764468911487", "8923317764468911487"},
		{"", "245745303", "245745303"},
		{"", "null", ""},
	}
	for _, tc := range cases {
		if got := pickTelegramUserID(tc.id, tc.sub); got != tc.want {
			t.Fatalf("pick(%q,%q) = %q, want %q", tc.id, tc.sub, got, tc.want)
		}
	}
}

func TestVerifyJWTSig(t *testing.T) {
	input := []byte("header.payload")

	// RS256
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(input)
	rsig, err := rsa.SignPKCS1v15(rand.Reader, rsaKey, 5, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	rjwk := jwkKey{
		N: base64.RawURLEncoding.EncodeToString(rsaKey.N.Bytes()),
		E: base64.RawURLEncoding.EncodeToString(big.NewInt(int64(rsaKey.E)).Bytes()),
	}
	if err := verifyJWTSig("RS256", rjwk, input, rsig); err != nil {
		t.Fatalf("RS256 failed: %v", err)
	}

	// ES256
	ecKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	r, s, err := ecdsa.Sign(rand.Reader, ecKey, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	esig := make([]byte, 64)
	r.FillBytes(esig[:32])
	s.FillBytes(esig[32:])
	ejwk := jwkKey{
		X: base64.RawURLEncoding.EncodeToString(ecKey.X.Bytes()),
		Y: base64.RawURLEncoding.EncodeToString(ecKey.Y.Bytes()),
	}
	if err := verifyJWTSig("ES256", ejwk, input, esig); err != nil {
		t.Fatalf("ES256 failed: %v", err)
	}

	// EdDSA
	edPub, edPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	edsig := ed25519.Sign(edPriv, input)
	edjwk := jwkKey{X: base64.RawURLEncoding.EncodeToString(edPub)}
	if err := verifyJWTSig("EdDSA", edjwk, input, edsig); err != nil {
		t.Fatalf("EdDSA failed: %v", err)
	}
}

func TestStoreTracksLyricsAndMessages(t *testing.T) {
	dir := t.TempDir()
	st, err := openStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	id, inserted, err := st.UpsertTrack(Track{
		UniqueID:    "doc:42",
		TGChannelID: 12345,
		TGPeerKind:  "channel",
		TGMessageID: 100,
		TGDocID:     42,
		TGDocHash:   99,
		TGFileRef:   []byte{1, 2, 3},
		TGDcID:      2,
		MimeType:    "audio/opus",
		FileName:    "hero.opus",
		SizeBytes:   4096,
		Title:       "Последний герой",
		Artist:      "Кино",
		Duration:    134,
	})
	if err != nil || !inserted || id <= 0 {
		t.Fatalf("UpsertTrack failed: id=%d ins=%v err=%v", id, inserted, err)
	}

	// Duplicate should update, not insert.
	id2, inserted2, err := st.UpsertTrack(Track{
		UniqueID:    "doc:42",
		TGChannelID: 12345,
		TGPeerKind:  "channel",
		TGMessageID: 100,
		TGDocID:     42,
		TGDocHash:   99,
		TGFileRef:   []byte{4, 5, 6},
		TGDcID:      2,
		Title:       "Последний герой",
		Artist:      "Кино",
		Duration:    134,
	})
	if err != nil || inserted2 || id2 != id {
		t.Fatalf("duplicate UpsertTrack mismatch: id=%d ins=%v err=%v", id2, inserted2, err)
	}

	// Attach lyrics by reply message ID.
	tid, err := st.AttachLyricsByMessage(12345, 100, "[00:01.00]Доброе утро", 101)
	if err != nil || tid != id {
		t.Fatalf("AttachLyricsByMessage failed: tid=%d err=%v", tid, err)
	}
	tr, err := st.GetTrack(id)
	if err != nil || tr.LyricsText != "[00:01.00]Доброе утро" {
		t.Fatalf("GetTrack lyrics mismatch: %+v err=%v", tr, err)
	}

	// Attach lyrics by stem fallback.
	if tid2, err := st.AttachLyricsByStem(12345, "hero", "[00:02.00]Updated", 102); err != nil || tid2 != id {
		t.Fatalf("AttachLyricsByStem failed: tid=%d err=%v", tid2, err)
	}
	list, err := st.ListTracks()
	if err != nil || len(list) != 1 || !list[0].HasLyrics || list[0].LyricsText != "" {
		t.Fatalf("ListTracks summary mismatch: %+v err=%v", list, err)
	}

	// Messages + KV.
	m, err := st.SaveMessage(ChatMessage{UserID: "1", UserName: "ib", Kind: "chat", Body: "hi"})
	if err != nil || m.ID == 0 {
		t.Fatalf("SaveMessage failed: %v", err)
	}
	msgs, err := st.RecentMessages(10, 0)
	if err != nil || len(msgs) != 1 || msgs[0].Body != "hi" {
		t.Fatalf("RecentMessages failed: %+v err=%v", msgs, err)
	}
	_ = st.SetJSON("history_ids", []int64{id})
	var q []int64
	if !st.GetJSON("history_ids", &q) || len(q) != 1 || q[0] != id {
		t.Fatalf("GetJSON failed: %+v", q)
	}

	// Likes toggle on/off.
	liked, err := st.ToggleLike(id, "8373146477")
	if err != nil || len(liked) != 1 || liked[0] != "8373146477" {
		t.Fatalf("ToggleLike add failed: %+v err=%v", liked, err)
	}
	liked, err = st.ToggleLike(id, "8373146477")
	if err != nil || len(liked) != 0 {
		t.Fatalf("ToggleLike remove failed: %+v err=%v", liked, err)
	}

	// Clear lyrics by message ID and delete track by message ID.
	clearedID, err := st.ClearLyricsByMessage(12345, 102)
	if err != nil || clearedID != id {
		t.Fatalf("ClearLyricsByMessage failed: id=%d err=%v", clearedID, err)
	}
	tr, _ = st.GetTrack(id)
	if tr.LyricsText != "" || tr.LyricsMsgID != 0 {
		t.Fatalf("expected cleared lyrics, got %+v", tr)
	}
	del, ok, err := st.DeleteTrackByMessage(12345, 100)
	if err != nil || !ok || del.ID != id {
		t.Fatalf("DeleteTrackByMessage failed: del=%+v ok=%v err=%v", del, ok, err)
	}
	if _, err := st.GetTrack(id); err == nil {
		t.Fatalf("expected deleted track to be missing")
	}
	_ = filepath.Base(dir)
	_ = json.Valid
}

func TestParseFFmpegDurationAndMIME(t *testing.T) {
	sample := "  Duration: 00:04:33.12, start: 0.000000, bitrate: 196 kb/s"
	got := parseFFmpegDuration(sample)
	if got < 273.1 || got > 273.2 {
		t.Fatalf("parseFFmpegDuration = %v", got)
	}
	if ct := audioContentType(Track{FileName: "song.opus"}); ct != "audio/ogg" {
		t.Fatalf("audioContentType = %q", ct)
	}
}

func TestLoudnessParseAndGain(t *testing.T) {
	sample := `[Parsed_ebur128_0 @ 0x123] Summary:

  Integrated loudness:
    I:         -12.9 LUFS
    Threshold: -23.5 LUFS

  Loudness range:
    LRA:        11.7 LU
    Threshold: -33.5 LUFS
    LRA low:   -21.6 LUFS
    LRA high:   -9.9 LUFS

  True peak:
    Peak:        1.1 dBFS`
	lufs, peak, lra, ok := parseEBUR128Summary(sample)
	if !ok || lufs != -12.9 || peak != 1.1 || lra != 11.7 {
		t.Fatalf("parseEBUR128Summary = (%v, %v, %v, %v)", lufs, peak, lra, ok)
	}

	ptr := func(v float64) *float64 { return &v }
	cases := []struct {
		name string
		tr   Track
		want float64
	}{
		{"missing", Track{}, 0},
		{"loud pop", Track{LoudnessLUFS: ptr(-5.0), TruePeakDB: ptr(3.2)}, -11.0},
		{"track 345", Track{LoudnessLUFS: ptr(-12.9), TruePeakDB: ptr(1.1)}, -3.1},
		{"peak limited", Track{LoudnessLUFS: ptr(-17.0), TruePeakDB: ptr(0.5)}, -1.5},
		{"quiet classical", Track{LoudnessLUFS: ptr(-24.0), TruePeakDB: ptr(-5.0)}, 0},
	}
	for _, tc := range cases {
		if got := trackGainDB(tc.tr); got != tc.want {
			t.Fatalf("%s: trackGainDB = %v, want %v", tc.name, got, tc.want)
		}
	}

	// Verify DB round-trip for loudness columns and missing-ID query.
	st, err := openStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	id, _, err := st.UpsertTrack(Track{
		UniqueID: "doc:77", TGDocID: 77, TGDocHash: 1, TGDcID: 2, Title: "Test",
	})
	if err != nil {
		t.Fatal(err)
	}
	missing, err := st.ListTrackIDsMissingLoudness()
	if err != nil || len(missing) != 1 || missing[0] != id {
		t.Fatalf("missing = %v err = %v", missing, err)
	}
	if err := st.UpdateLoudness(id, -12.9, 1.1, 11.7); err != nil {
		t.Fatal(err)
	}
	missing, err = st.ListTrackIDsMissingLoudness()
	if err != nil || len(missing) != 0 {
		t.Fatalf("expected 0 missing, got %v err = %v", missing, err)
	}
	got, err := st.GetTrack(id)
	if err != nil || got.LoudnessLUFS == nil || *got.LoudnessLUFS != -12.9 {
		t.Fatalf("GetTrack loudness = %+v err = %v", got.LoudnessLUFS, err)
	}
	if g := got.withURLs().GainDB; g != -3.1 {
		t.Fatalf("withURLs GainDB = %v, want -3.1", g)
	}
}

func TestStationsAndHidden(t *testing.T) {
	nw := computeStationMask("new wave, synthpop, gothic rock")
	if nw&stationBit("synth") == 0 || nw&stationBit("classical") != 0 {
		t.Fatalf("unexpected mask for synth: %b", nw)
	}
	goth := computeStationMask("gothic metal, darkwave")
	if goth&stationBit("industrial") == 0 || goth&stationBit("synth") == 0 {
		t.Fatalf("unexpected mask for gothic metal: %b", goth)
	}
	eth := computeStationMask("ethereal")
	if eth&stationBit("ethereal") == 0 || eth&stationBit("ambient") != 0 || eth&stationBit("anime") != 0 {
		t.Fatalf("unexpected mask for ethereal: %b", eth)
	}
	st, err := openStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	id1, _, _ := st.UpsertTrack(Track{UniqueID: "doc:1", TGDocID: 1, TGDocHash: 1, TGDcID: 1, Title: "Soft"})
	id2, _, _ := st.UpsertTrack(Track{UniqueID: "doc:2", TGDocID: 2, TGDocHash: 1, TGDcID: 1, Title: "Heavy"})
	if err := st.SetTrackMeta(id1, "new wave", false); err != nil {
		t.Fatal(err)
	}
	if err := st.SetTrackMeta(id2, "heavy metal", true); err != nil {
		t.Fatal(err)
	}
	vis, err := st.ListVisibleTracks()
	if err != nil || len(vis) != 1 || vis[0].ID != id1 {
		t.Fatalf("visible = %+v err = %v", vis, err)
	}
	infos := buildStationInfos(append(vis, Track{ID: id2, Genres: "heavy metal", Hidden: true}))
	if infos[0].ID != "all" || infos[0].Count != 1 {
		t.Fatalf("all station count = %+v", infos[0])
	}
	if infos[1].ID != "synth" || infos[1].Count != 1 {
		t.Fatalf("synth station count = %+v", infos[1])
	}
	// SetStation keeps current track, clears pending requests, and persists station.
	p := newPlayer(t.Context(), Config{BufferDir: t.TempDir()}, st)
	cur, _ := st.GetTrack(id1)
	p.mu.Lock()
	p.current = &cur
	p.requests = []int64{id1}
	p.upcomingID = id1
	p.mu.Unlock()
	p.SetStation("synth")
	snap := p.Snapshot()
	if snap.Station != "synth" {
		t.Fatalf("station = %q, want synth", snap.Station)
	}
	if snap.Track == nil || snap.Track.ID != id1 {
		t.Fatalf("expected current track preserved, got %+v", snap.Track)
	}
	if len(snap.RequestIDs) != 0 {
		t.Fatalf("expected requests cleared, got %v", snap.RequestIDs)
	}
}
