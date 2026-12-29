package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

type Track struct {
	ID            int64   `json:"id"`
	UniqueID      string  `json:"unique_id"`
	TGChannelID   int64   `json:"-"`
	TGAccessHash  int64   `json:"-"`
	TGPeerKind    string  `json:"-"` // "channel" | "user"
	TGMessageID   int     `json:"-"`
	TGDocID       int64   `json:"-"`
	TGDocHash     int64   `json:"-"`
	TGFileRef     []byte  `json:"-"`
	TGDcID        int     `json:"-"`
	MimeType      string  `json:"mime_type"`
	FileName      string  `json:"file_name"`
	SizeBytes     int64   `json:"size_bytes"`
	Title         string  `json:"title"`
	Artist        string  `json:"artist,omitempty"`
	Album         string  `json:"album,omitempty"`
	Duration      float64 `json:"duration,omitempty"`
	HasLyrics     bool    `json:"has_lyrics"`
	LyricsText    string  `json:"-"`
	LyricsMsgID   int     `json:"-"`
	AudioURL      string   `json:"stream_url,omitempty"`
	StreamMime    string   `json:"stream_mime,omitempty"`
	CoverURL      string   `json:"cover_url,omitempty"`
	LyricsURL     string   `json:"lyrics_url,omitempty"`
	LikedBy       []string `json:"liked_by,omitempty"`
	LoudnessLUFS  *float64 `json:"-"`
	TruePeakDB    *float64 `json:"-"`
	LoudnessLRA   *float64 `json:"-"`
	GainDB        float64  `json:"gain_db,omitempty"`
	Genres        string   `json:"-"`
	Hidden        bool     `json:"-"`
	StationMask   uint16   `json:"station_mask,omitempty"`
	CreatedAt     int64    `json:"created_at"`
}

const (
	targetLUFS    = -16.0
	maxTruePeakDB = -1.0
)

// trackGainDB computes downward-only loudness attenuation (Apple Sound Check / AES TD1008):
// never boosts quiet/classical tracks and caps true peak at -1.0 dBTP to prevent clipping.
func trackGainDB(t Track) float64 {
	if t.LoudnessLUFS == nil || math.IsNaN(*t.LoudnessLUFS) || math.IsInf(*t.LoudnessLUFS, 0) {
		return 0
	}
	g := targetLUFS - *t.LoudnessLUFS
	if t.TruePeakDB != nil && !math.IsNaN(*t.TruePeakDB) && !math.IsInf(*t.TruePeakDB, 0) {
		if peakCap := maxTruePeakDB - *t.TruePeakDB; peakCap < g {
			g = peakCap
		}
	}
	if g > 0 {
		return 0
	}
	if g < -24 {
		return -24
	}
	return math.Round(g*100) / 100
}

func streamFormat(t Track) (mime, ffmpegFmt string, flags []string) {
	// Strip container/stream metadata & chapters: Chromium MSE strictly rejects non-ASCII WebM TrackName.
	base := []string{"-map_metadata", "-1", "-map_metadata:s", "-1", "-map_chapters", "-1"}
	ext := strings.ToLower(filepath.Ext(t.FileName))
	if strings.Contains(strings.ToLower(t.MimeType), "mp4") || ext == ".m4a" || ext == ".aac" || ext == ".mp4" {
		return `audio/mp4; codecs="mp4a.40.2"`, "mp4", append(base,
			"-movflags", "frag_keyframe+empty_moov+default_base_moof",
			"-frag_duration", "1000000",
		)
	}
	return `audio/webm; codecs="opus"`, "webm", append(base,
		"-live", "1",
		"-cluster_time_limit", "500",
	)
}

func (t *Track) withURLs() Track {
	cp := *t
	cp.HasLyrics = cp.HasLyrics || strings.TrimSpace(cp.LyricsText) != ""
	cp.AudioURL = fmt.Sprintf("/api/stream/%d?v=2", cp.ID)
	cp.StreamMime, _, _ = streamFormat(cp)
	cp.CoverURL = fmt.Sprintf("/api/cover/%d?v=2", cp.ID)
	if cp.HasLyrics {
		cp.LyricsURL = fmt.Sprintf("/api/lyrics/%d", cp.ID)
	}
	cp.GainDB = trackGainDB(cp)
	cp.StationMask = computeStationMask(cp.Genres)
	return cp
}

type ChatMessage struct {
	ID          int64  `json:"id"`
	UserID      string `json:"user_id"`
	UserName    string `json:"user_name"`
	UserPicture string `json:"user_picture,omitempty"`
	Kind        string `json:"kind"` // "chat" | "system"
	Body        string `json:"body"`
	CreatedAt   int64  `json:"created_at"`
}

type Store struct {
	db *sql.DB
}

func openStore(dataDir string) (*Store, error) {
	dbPath := filepath.Join(dataDir, "radio.db")
	dsn := fmt.Sprintf("file:%s?_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=busy_timeout(5000)&_pragma=cache_size(-4000)&_pragma=temp_store(MEMORY)", dbPath)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)

	schema := `
CREATE TABLE IF NOT EXISTS tracks (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  unique_id TEXT NOT NULL UNIQUE,
  tg_channel_id INTEGER NOT NULL DEFAULT 0,
  tg_access_hash INTEGER NOT NULL DEFAULT 0,
  tg_peer_kind TEXT NOT NULL DEFAULT 'channel',
  tg_message_id INTEGER NOT NULL DEFAULT 0,
  tg_doc_id INTEGER NOT NULL,
  tg_doc_access_hash INTEGER NOT NULL,
  tg_file_ref BLOB,
  tg_dc_id INTEGER NOT NULL,
  mime_type TEXT NOT NULL DEFAULT '',
  file_name TEXT NOT NULL DEFAULT '',
  size_bytes INTEGER NOT NULL DEFAULT 0,
  title TEXT NOT NULL,
  artist TEXT NOT NULL DEFAULT '',
  album TEXT NOT NULL DEFAULT '',
  duration REAL NOT NULL DEFAULT 0,
  lyrics_text TEXT NOT NULL DEFAULT '',
  lyrics_msg_id INTEGER NOT NULL DEFAULT 0,
  lufs REAL,
  peak_db REAL,
  lra REAL,
  genres TEXT NOT NULL DEFAULT '',
  hidden INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_tracks_chan_msg ON tracks(tg_channel_id, tg_message_id);

CREATE TABLE IF NOT EXISTS messages (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  user_id TEXT NOT NULL,
  user_name TEXT NOT NULL,
  user_picture TEXT NOT NULL DEFAULT '',
  kind TEXT NOT NULL DEFAULT 'chat',
  body TEXT NOT NULL,
  created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_messages_id ON messages(id DESC);

CREATE TABLE IF NOT EXISTS kv (
  key TEXT PRIMARY KEY,
  value TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS likes (
  track_id INTEGER NOT NULL,
  user_id TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  PRIMARY KEY (track_id, user_id)
);
CREATE INDEX IF NOT EXISTS idx_likes_track ON likes(track_id);
`
	if _, err := db.Exec(schema); err != nil {
		_ = db.Close()
		return nil, err
	}
	// Idempotent column migrations for existing radio.db files.
	for _, col := range []string{"lufs REAL", "peak_db REAL", "lra REAL", "genres TEXT NOT NULL DEFAULT ''", "hidden INTEGER NOT NULL DEFAULT 0"} {
		_, _ = db.Exec("ALTER TABLE tracks ADD COLUMN " + col)
	}
	return &Store{db: db}, nil
}

func (s *Store) Close() error {
	return s.db.Close()
}

func (s *Store) UpsertTrack(t Track) (int64, bool, error) {
	now := t.CreatedAt
	if now == 0 {
		now = time.Now().Unix()
	}
	var existingID int64
	err := s.db.QueryRow(`SELECT id FROM tracks WHERE unique_id = ?`, t.UniqueID).Scan(&existingID)
	if err == nil {
		_, err = s.db.Exec(`
UPDATE tracks
SET tg_channel_id=?, tg_access_hash=?, tg_peer_kind=?, tg_message_id=?,
    tg_doc_id=?, tg_doc_access_hash=?, tg_file_ref=?, tg_dc_id=?,
    mime_type=CASE WHEN ? <> '' THEN ? ELSE mime_type END,
    file_name=CASE WHEN ? <> '' THEN ? ELSE file_name END,
    size_bytes=CASE WHEN ? > 0 THEN ? ELSE size_bytes END,
    title=CASE WHEN ? <> '' THEN ? ELSE title END,
    artist=CASE WHEN ? <> '' THEN ? ELSE artist END,
    album=CASE WHEN ? <> '' THEN ? ELSE album END,
    duration=CASE WHEN ? > 0 THEN ? ELSE duration END
WHERE id=?`,
			t.TGChannelID, t.TGAccessHash, t.TGPeerKind, t.TGMessageID,
			t.TGDocID, t.TGDocHash, t.TGFileRef, t.TGDcID,
			t.MimeType, t.MimeType, t.FileName, t.FileName, t.SizeBytes, t.SizeBytes,
			t.Title, t.Title, t.Artist, t.Artist, t.Album, t.Album, t.Duration, t.Duration,
			existingID,
		)
		return existingID, false, err
	}
	if err != sql.ErrNoRows {
		return 0, false, err
	}
	res, err := s.db.Exec(`
INSERT INTO tracks (
  unique_id, tg_channel_id, tg_access_hash, tg_peer_kind, tg_message_id,
  tg_doc_id, tg_doc_access_hash, tg_file_ref, tg_dc_id,
  mime_type, file_name, size_bytes, title, artist, album, duration,
  lyrics_text, lyrics_msg_id, created_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		t.UniqueID, t.TGChannelID, t.TGAccessHash, t.TGPeerKind, t.TGMessageID,
		t.TGDocID, t.TGDocHash, t.TGFileRef, t.TGDcID,
		t.MimeType, t.FileName, t.SizeBytes, t.Title, t.Artist, t.Album, t.Duration,
		t.LyricsText, t.LyricsMsgID, now,
	)
	if err != nil {
		return 0, false, err
	}
	id, err := res.LastInsertId()
	return id, true, err
}

func (s *Store) UpdateFileRef(id int64, fileRef []byte) error {
	_, err := s.db.Exec(`UPDATE tracks SET tg_file_ref=? WHERE id=?`, fileRef, id)
	return err
}

func (s *Store) UpdateMetadata(id int64, title, artist, album string, duration float64) error {
	_, err := s.db.Exec(`
UPDATE tracks
SET title = CASE WHEN ? <> '' THEN ? ELSE title END,
    artist = CASE WHEN ? <> '' THEN ? ELSE artist END,
    album = CASE WHEN ? <> '' THEN ? ELSE album END,
    duration = CASE WHEN ? > 0 THEN ? ELSE duration END
WHERE id = ?`,
		title, title, artist, artist, album, album, duration, duration, id,
	)
	return err
}

func (s *Store) AttachLyricsByMessage(channelID int64, replyMsgID int, lyrics string, lyricsMsgID int) (int64, error) {
	var id int64
	err := s.db.QueryRow(`SELECT id FROM tracks WHERE tg_channel_id=? AND tg_message_id=?`, channelID, replyMsgID).Scan(&id)
	if err != nil {
		return 0, err
	}
	_, err = s.db.Exec(`UPDATE tracks SET lyrics_text=?, lyrics_msg_id=? WHERE id=?`, lyrics, lyricsMsgID, id)
	return id, err
}

func (s *Store) AttachLyricsByStem(channelID int64, stem string, lyrics string, lyricsMsgID int) (int64, error) {
	stem = strings.ToLower(strings.TrimSpace(stem))
	if stem == "" {
		return 0, sql.ErrNoRows
	}
	rows, err := s.db.Query(`SELECT id, file_name FROM tracks WHERE tg_channel_id=? ORDER BY id DESC LIMIT 200`, channelID)
	if err != nil {
		return 0, err
	}
	var matchID int64
	for rows.Next() {
		var id int64
		var fn string
		if err := rows.Scan(&id, &fn); err != nil {
			continue
		}
		base := strings.ToLower(strings.TrimSuffix(filepath.Base(fn), filepath.Ext(fn)))
		if base == stem {
			matchID = id
			break
		}
	}
	_ = rows.Close()
	if matchID == 0 {
		return 0, sql.ErrNoRows
	}
	_, err = s.db.Exec(`UPDATE tracks SET lyrics_text=?, lyrics_msg_id=? WHERE id=?`, lyrics, lyricsMsgID, matchID)
	return matchID, err
}

func (s *Store) UpdateLoudness(id int64, lufs, peakDB, lra float64) error {
	_, err := s.db.Exec(`UPDATE tracks SET lufs=?, peak_db=?, lra=? WHERE id=?`, lufs, peakDB, lra, id)
	return err
}

func (s *Store) ListTrackIDsMissingLoudness() ([]int64, error) {
	rows, err := s.db.Query(`SELECT id FROM tracks WHERE lufs IS NULL ORDER BY id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

func scanTrack(scanner interface{ Scan(...any) error }) (Track, error) {
	var t Track
	var hidden int
	var lufs, peakDB, lra sql.NullFloat64
	err := scanner.Scan(
		&t.ID, &t.UniqueID, &t.TGChannelID, &t.TGAccessHash, &t.TGPeerKind, &t.TGMessageID,
		&t.TGDocID, &t.TGDocHash, &t.TGFileRef, &t.TGDcID,
		&t.MimeType, &t.FileName, &t.SizeBytes, &t.Title, &t.Artist, &t.Album, &t.Duration,
		&t.LyricsText, &t.LyricsMsgID, &lufs, &peakDB, &lra, &t.Genres, &hidden, &t.CreatedAt,
	)
	t.Hidden = hidden != 0
	if lufs.Valid {
		v := lufs.Float64
		t.LoudnessLUFS = &v
	}
	if peakDB.Valid {
		v := peakDB.Float64
		t.TruePeakDB = &v
	}
	if lra.Valid {
		v := lra.Float64
		t.LoudnessLRA = &v
	}
	return t, err
}

func scanTrackSummary(scanner interface{ Scan(...any) error }) (Track, error) {
	var t Track
	var hasLyrics, hidden int
	var lufs, peakDB, lra sql.NullFloat64
	err := scanner.Scan(
		&t.ID, &t.UniqueID, &t.TGChannelID, &t.TGAccessHash, &t.TGPeerKind, &t.TGMessageID,
		&t.TGDocID, &t.TGDocHash, &t.TGFileRef, &t.TGDcID,
		&t.MimeType, &t.FileName, &t.SizeBytes, &t.Title, &t.Artist, &t.Album, &t.Duration,
		&hasLyrics, &t.LyricsMsgID, &lufs, &peakDB, &lra, &t.Genres, &hidden, &t.CreatedAt,
	)
	t.HasLyrics = hasLyrics != 0
	t.Hidden = hidden != 0
	if lufs.Valid {
		v := lufs.Float64
		t.LoudnessLUFS = &v
	}
	if peakDB.Valid {
		v := peakDB.Float64
		t.TruePeakDB = &v
	}
	if lra.Valid {
		v := lra.Float64
		t.LoudnessLRA = &v
	}
	return t, err
}

const trackCols = `id, unique_id, tg_channel_id, tg_access_hash, tg_peer_kind, tg_message_id,
  tg_doc_id, tg_doc_access_hash, tg_file_ref, tg_dc_id,
  mime_type, file_name, size_bytes, title, artist, album, duration,
  lyrics_text, lyrics_msg_id, lufs, peak_db, lra, genres, hidden, created_at`

const listTrackCols = `id, unique_id, tg_channel_id, tg_access_hash, tg_peer_kind, tg_message_id,
  tg_doc_id, tg_doc_access_hash, tg_file_ref, tg_dc_id,
  mime_type, file_name, size_bytes, title, artist, album, duration,
  CASE WHEN TRIM(lyrics_text) <> '' THEN 1 ELSE 0 END, lyrics_msg_id, lufs, peak_db, lra, genres, hidden, created_at`

func (s *Store) GetTrack(id int64) (Track, error) {
	row := s.db.QueryRow(`SELECT `+trackCols+` FROM tracks WHERE id=?`, id)
	t, err := scanTrack(row)
	if err != nil {
		return t, err
	}
	t.LikedBy = s.TrackLikes(t.ID)
	return t, nil
}

func (s *Store) ListVisibleTracks() ([]Track, error) {
	all, err := s.ListTracks()
	if err != nil {
		return nil, err
	}
	out := make([]Track, 0, len(all))
	for _, t := range all {
		if !t.Hidden {
			out = append(out, t)
		}
	}
	return out, nil
}

func (s *Store) SetTrackMeta(id int64, genres string, hidden bool) error {
	h := 0
	if hidden {
		h = 1
	}
	_, err := s.db.Exec(`UPDATE tracks SET genres=?, hidden=? WHERE id=?`, strings.TrimSpace(genres), h, id)
	return err
}

func (s *Store) ListTracks() ([]Track, error) {
	rows, err := s.db.Query(`SELECT ` + listTrackCols + ` FROM tracks ORDER BY id DESC`)
	if err != nil {
		return nil, err
	}
	var out []Track
	for rows.Next() {
		t, err := scanTrackSummary(rows)
		if err != nil {
			_ = rows.Close()
			return nil, err
		}
		out = append(out, t)
	}
	err = rows.Err()
	_ = rows.Close()
	if err != nil {
		return nil, err
	}
	likesMap := s.AllLikes()
	for i := range out {
		out[i].LikedBy = likesMap[out[i].ID]
	}
	return out, nil
}

func (s *Store) ToggleLike(trackID int64, userID string) ([]string, error) {
	var exists int
	err := s.db.QueryRow(`SELECT 1 FROM likes WHERE track_id=? AND user_id=?`, trackID, userID).Scan(&exists)
	if err == nil {
		_, err = s.db.Exec(`DELETE FROM likes WHERE track_id=? AND user_id=?`, trackID, userID)
	} else if err == sql.ErrNoRows {
		_, err = s.db.Exec(`INSERT INTO likes (track_id, user_id, created_at) VALUES (?, ?, ?)`, trackID, userID, time.Now().Unix())
	}
	if err != nil {
		return nil, err
	}
	return s.TrackLikes(trackID), nil
}

func (s *Store) TrackLikes(trackID int64) []string {
	rows, err := s.db.Query(`SELECT user_id FROM likes WHERE track_id=? ORDER BY created_at ASC`, trackID)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var uid string
		if rows.Scan(&uid) == nil {
			out = append(out, uid)
		}
	}
	return out
}

func (s *Store) AllLikes() map[int64][]string {
	rows, err := s.db.Query(`SELECT track_id, user_id FROM likes ORDER BY created_at ASC`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	m := map[int64][]string{}
	for rows.Next() {
		var tid int64
		var uid string
		if rows.Scan(&tid, &uid) == nil {
			m[tid] = append(m[tid], uid)
		}
	}
	return m
}

func (s *Store) TrackCount() int {
	var n int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM tracks`).Scan(&n)
	return n
}

func (s *Store) SaveMessage(m ChatMessage) (ChatMessage, error) {
	if m.CreatedAt == 0 {
		m.CreatedAt = time.Now().Unix()
	}
	res, err := s.db.Exec(
		`INSERT INTO messages (user_id, user_name, user_picture, kind, body, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		m.UserID, m.UserName, m.UserPicture, m.Kind, m.Body, m.CreatedAt,
	)
	if err != nil {
		return m, err
	}
	m.ID, _ = res.LastInsertId()
	return m, nil
}

func (s *Store) RecentMessages(limit int, beforeID int64) ([]ChatMessage, error) {
	if limit <= 0 || limit > 200 {
		limit = 80
	}
	var (
		rows *sql.Rows
		err  error
	)
	if beforeID > 0 {
		rows, err = s.db.Query(`
SELECT id, user_id, user_name, user_picture, kind, body, created_at
FROM messages WHERE id < ? ORDER BY id DESC LIMIT ?`, beforeID, limit)
	} else {
		rows, err = s.db.Query(`
SELECT id, user_id, user_name, user_picture, kind, body, created_at
FROM messages ORDER BY id DESC LIMIT ?`, limit)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var rev []ChatMessage
	for rows.Next() {
		var m ChatMessage
		if err := rows.Scan(&m.ID, &m.UserID, &m.UserName, &m.UserPicture, &m.Kind, &m.Body, &m.CreatedAt); err != nil {
			return nil, err
		}
		rev = append(rev, m)
	}
	out := make([]ChatMessage, len(rev))
	for i := range rev {
		out[len(rev)-1-i] = rev[i]
	}
	return out, rows.Err()
}

func (s *Store) GetKV(key string) string {
	var v string
	_ = s.db.QueryRow(`SELECT value FROM kv WHERE key=?`, key).Scan(&v)
	return v
}

func (s *Store) SetKV(key, value string) error {
	_, err := s.db.Exec(`INSERT INTO kv (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, value)
	return err
}

func (s *Store) ListKVPrefix(prefix string) map[string]string {
	rows, err := s.db.Query(`SELECT key, value FROM kv WHERE key LIKE ?`, prefix+"%")
	if err != nil {
		return nil
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var k, v string
		if rows.Scan(&k, &v) == nil {
			out[k] = v
		}
	}
	return out
}

func (s *Store) GetJSON(key string, out any) bool {
	v := s.GetKV(key)
	if v == "" {
		return false
	}
	return json.Unmarshal([]byte(v), out) == nil
}

func (s *Store) SetJSON(key string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return s.SetKV(key, string(b))
}

func (s *Store) DeleteTrackByMessage(channelID int64, msgID int) (Track, bool, error) {
	var (
		t   Track
		err error
	)
	err = s.db.QueryRow(`SELECT id, title, file_name, mime_type FROM tracks WHERE tg_channel_id=? AND tg_message_id=?`, channelID, msgID).
		Scan(&t.ID, &t.Title, &t.FileName, &t.MimeType)
	if err == sql.ErrNoRows {
		return Track{}, false, nil
	}
	if err != nil {
		return Track{}, false, err
	}
	_, _ = s.db.Exec(`DELETE FROM likes WHERE track_id=?`, t.ID)
	if _, err := s.db.Exec(`DELETE FROM tracks WHERE id=?`, t.ID); err != nil {
		return Track{}, false, err
	}
	return t, true, nil
}

func (s *Store) ClearLyricsByMessage(channelID int64, msgID int) (int64, error) {
	var trackID int64
	err := s.db.QueryRow(`SELECT id FROM tracks WHERE tg_channel_id=? AND lyrics_msg_id=?`, channelID, msgID).Scan(&trackID)
	if err == sql.ErrNoRows {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if _, err := s.db.Exec(`UPDATE tracks SET lyrics_text='', lyrics_msg_id=0 WHERE id=?`, trackID); err != nil {
		return 0, err
	}
	return trackID, nil
}
