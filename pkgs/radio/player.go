package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"math/rand/v2"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/dhowden/tag"
)

const maxHistory = 20

type RadioSnapshot struct {
	Status      string  `json:"status"` // "play" | "stop" | "loading"
	LoadingNext bool    `json:"loading_next,omitempty"`
	StartedAtMs int64   `json:"started_at_ms"`
	Elapsed     float64 `json:"elapsed"`
	Duration    float64 `json:"duration"`
	ServerNowMs int64   `json:"server_now_ms"`
	Track       *Track  `json:"track,omitempty"`
	NextTrack   *Track  `json:"next_track,omitempty"`
}

type wsEnvelope struct {
	Type        string        `json:"type"`
	Me          *User         `json:"me,omitempty"`
	Radio       RadioSnapshot `json:"radio"`
	Members     []User        `json:"members,omitempty"`
	Messages    []ChatMessage `json:"messages,omitempty"`
	Message     *ChatMessage  `json:"message,omitempty"`
	TrackID     int64         `json:"track_id,omitempty"`
	LikedBy     []string      `json:"liked_by,omitempty"`
	ClientT0    int64         `json:"t0,omitempty"`
	ServerNowMs int64         `json:"server_now_ms,omitempty"`
}

type wsClient struct {
	conn *websocket.Conn
	user User
	send chan []byte
}

type cachedCover struct {
	data []byte
	mime string
}

type bufCall struct {
	done chan struct{}
	name string
	err  error
}

type Player struct {
	cfg   Config
	store *Store
	tg    *TGClient

	mu          sync.Mutex
	status      string // "play" | "stop" | "loading"
	loadingNext bool
	startedAt   time.Time
	pausedAtSec float64
	duration    float64
	history     []int64 // oldest -> newest, capped at maxHistory
	requests    []int64 // strictly FIFO up-next requests (A -> B -> C)
	upcomingID  int64   // pre-picked next track ID when requests is empty
	current     *Track
	loading     bool
	playGen     uint64
	advanceGen  uint64
	advanceTmr  *time.Timer

	bufMu     sync.Mutex
	bufFlight map[int64]*bufCall
	warmCh    chan int64

	coverMu    sync.Mutex
	covers     map[int64]cachedCover
	coverOrder []int64
	coverBytes int

	wsMu    sync.RWMutex
	clients map[*wsClient]struct{}

	ctx context.Context
}

var ffmpegDurRe = regexp.MustCompile(`Duration:\s*(\d+):(\d+):(\d+(?:\.\d+)?)`)

func newPlayer(ctx context.Context, cfg Config, store *Store) *Player {
	p := &Player{
		cfg:       cfg,
		store:     store,
		status:    "stop",
		bufFlight: map[int64]*bufCall{},
		warmCh:    make(chan int64, 2048),
		covers:    map[int64]cachedCover{},
		clients:   map[*wsClient]struct{}{},
		ctx:       ctx,
	}
	p.loadState()
	return p
}

func (p *Player) SetTG(tg *TGClient) {
	p.tg = tg
}

func (p *Player) loadState() {
	var hist, reqs []int64
	if p.store.GetJSON("history_ids", &hist) {
		if len(hist) > maxHistory {
			hist = hist[len(hist)-maxHistory:]
		}
		p.history = hist
	}
	if p.store.GetJSON("request_ids", &reqs) {
		p.requests = reqs
	}
	if cid, err := strconv.ParseInt(p.store.GetKV("current_track_id"), 10, 64); err == nil && cid > 0 {
		if t, err := p.store.GetTrack(cid); err == nil {
			p.current = &t
			p.duration = t.Duration
		}
	}
}

func (p *Player) saveStateLocked() {
	_ = p.store.SetJSON("history_ids", p.history)
	_ = p.store.SetJSON("request_ids", p.requests)
	var cid int64
	if p.current != nil {
		cid = p.current.ID
	}
	_ = p.store.SetKV("current_track_id", strconv.FormatInt(cid, 10))
}

func (p *Player) hasListeners() bool {
	p.wsMu.RLock()
	defer p.wsMu.RUnlock()
	return len(p.clients) > 0
}

func (p *Player) pauseForIdle() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.status != "play" {
		return
	}
	elapsed := 0.0
	if !p.startedAt.IsZero() {
		elapsed = time.Since(p.startedAt).Seconds()
	}
	if p.duration > 0 && elapsed > p.duration {
		elapsed = p.duration
	}
	p.pausedAtSec = elapsed
	p.startedAt = time.Time{}
	p.status = "stop"
	if p.advanceTmr != nil {
		p.advanceTmr.Stop()
		p.advanceTmr = nil
	}
	p.advanceGen++
}

func (p *Player) resumeFromIdle() {
	p.mu.Lock()
	if p.status == "play" || p.loading {
		p.mu.Unlock()
		return
	}
	if p.current != nil {
		elapsed := p.pausedAtSec
		if p.duration > 0 && elapsed >= p.duration {
			elapsed = 0
		}
		p.status = "play"
		p.startedAt = time.Now().Add(-time.Duration(elapsed * float64(time.Second)))
		remaining := p.duration - elapsed
		if remaining < 0 {
			remaining = 0
		}
		p.scheduleAdvanceLocked(remaining)
		p.mu.Unlock()
		p.broadcastRadio()
		return
	}
	p.mu.Unlock()
	go p.Next()
}

func (p *Player) Start() {
	p.pruneBufferLRU(nil)
	// Bounded background warm workers (2) so bulk channel ingests never stampede Telegram or CPU.
	for i := 0; i < 2; i++ {
		go p.warmWorker()
	}
	// Stay paused until first listener connects; warm tracks on ingest anyway.
	if p.hasListeners() {
		if p.current != nil {
			p.resumeFromIdle()
		} else {
			go p.Next()
		}
	}
}

func (p *Player) warmWorker() {
	for {
		select {
		case <-p.ctx.Done():
			return
		case id := <-p.warmCh:
			p.warmTrack(id)
		}
	}
}

func (p *Player) OnTrackAdded(id int64, inserted bool) {
	if !inserted {
		return
	}
	select {
	case p.warmCh <- id:
	default:
		// Queue full; track will be fetched lazily on play or prefetch.
	}
	p.mu.Lock()
	shouldStart := p.current == nil && !p.loading && p.hasListeners()
	p.mu.Unlock()
	if shouldStart {
		go p.playTrack(id, false)
	}
}

func (p *Player) warmTrack(id int64) {
	t, err := p.store.GetTrack(id)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(p.ctx, 2*time.Minute)
	_, err = p.ensureBuffered(ctx, t)
	cancel()
	if err != nil {
		return
	}
	p.mu.Lock()
	keep := p.bufKeepSetLocked()
	p.mu.Unlock()
	p.pruneBufferLRU(keep)
}

func (p *Player) OnLyricsUpdated(trackID int64) {
	p.mu.Lock()
	matches := p.current != nil && p.current.ID == trackID
	if matches {
		if t, err := p.store.GetTrack(trackID); err == nil {
			p.current = &t
		}
	}
	p.mu.Unlock()
	if matches {
		p.broadcastRadio()
	}
}

func (p *Player) bufFileName(t Track) string {
	ext := strings.ToLower(filepath.Ext(t.FileName))
	if ext == "" {
		ext = extForMime(t.MimeType)
	}
	return fmt.Sprintf("track-%d%s", t.ID, ext)
}

func (p *Player) ensureBuffered(ctx context.Context, t Track) (string, error) {
	name := p.bufFileName(t)
	abs := filepath.Join(p.cfg.BufferDir, name)
	if fi, err := os.Stat(abs); err == nil && fi.Size() > 0 {
		now := time.Now()
		_ = os.Chtimes(abs, now, now)
		return name, nil
	}
	if p.tg == nil || !p.tg.Enabled() {
		return "", fmt.Errorf("mtproto client disabled")
	}

	// Singleflight per track ID so concurrent play/prefetch/warm never fight over the same .part file.
	p.bufMu.Lock()
	if call, ok := p.bufFlight[t.ID]; ok {
		p.bufMu.Unlock()
		select {
		case <-call.done:
			return call.name, call.err
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	call := &bufCall{done: make(chan struct{})}
	p.bufFlight[t.ID] = call
	p.bufMu.Unlock()

	dlErr := p.tg.DownloadTrack(ctx, t, abs)
	if dlErr == nil {
		p.enrichFromFile(t.ID, abs)
		call.name = name
	} else {
		call.err = dlErr
	}

	p.bufMu.Lock()
	delete(p.bufFlight, t.ID)
	p.bufMu.Unlock()
	close(call.done)

	return call.name, call.err
}

func (p *Player) enrichFromFile(trackID int64, absPath string) {
	var title, artist, album string
	if f, err := os.Open(absPath); err == nil {
		if m, err := tag.ReadFrom(f); err == nil {
			title, artist, album = m.Title(), m.Artist(), m.Album()
			if pic := m.Picture(); pic != nil && len(pic.Data) > 0 && len(pic.Data) <= 4<<20 {
				mime := pic.MIMEType
				if mime == "" {
					mime = "image/jpeg"
				}
				p.putCover(trackID, pic.Data, mime)
			}
		}
		_ = f.Close()
	}
	dur := p.probeDurationFFmpeg(absPath)
	_ = p.store.UpdateMetadata(trackID, title, artist, album, dur)
}

func parseFFmpegDuration(output string) float64 {
	m := ffmpegDurRe.FindStringSubmatch(output)
	if len(m) != 4 {
		return 0
	}
	h, _ := strconv.Atoi(m[1])
	min, _ := strconv.Atoi(m[2])
	sec, _ := strconv.ParseFloat(m[3], 64)
	return float64(h*3600+min*60) + sec
}

func (p *Player) probeDurationFFmpeg(absPath string) float64 {
	ctx, cancel := context.WithTimeout(p.ctx, 6*time.Second)
	defer cancel()
	// Fast header-only duration probe via ffprobe (~15ms, zero audio decoding).
	cmd := exec.CommandContext(ctx, "ffprobe",
		"-v", "error",
		"-show_entries", "format=duration",
		"-of", "csv=p=0",
		absPath,
	)
	if out, err := cmd.Output(); err == nil {
		if dur, perr := strconv.ParseFloat(strings.TrimSpace(string(out)), 64); perr == nil && dur > 0 {
			return dur
		}
	}
	// Fallback header inspection without decoding the full stream (-f null -).
	cmd2 := exec.CommandContext(ctx, "ffmpeg", "-hide_banner", "-i", absPath)
	out2, _ := cmd2.CombinedOutput()
	return parseFFmpegDuration(string(out2))
}

func audioContentType(t Track) string {
	switch strings.ToLower(filepath.Ext(t.FileName)) {
	case ".opus", ".ogg", ".oga":
		return "audio/ogg"
	case ".mp3":
		return "audio/mpeg"
	case ".m4a", ".mp4", ".aac":
		return "audio/mp4"
	case ".flac":
		return "audio/flac"
	case ".wav":
		return "audio/wav"
	}
	if strings.HasPrefix(t.MimeType, "audio/") {
		return t.MimeType
	}
	return "application/octet-stream"
}

func (p *Player) putCover(id int64, data []byte, mime string) {
	p.coverMu.Lock()
	defer p.coverMu.Unlock()
	if old, ok := p.covers[id]; ok {
		p.coverBytes -= len(old.data)
	}
	p.covers[id] = cachedCover{data: data, mime: mime}
	p.coverBytes += len(data)
	p.coverOrder = append(p.coverOrder, id)
	for (p.coverBytes > 24<<20 || len(p.covers) > 48) && len(p.coverOrder) > 1 {
		evict := p.coverOrder[0]
		p.coverOrder = p.coverOrder[1:]
		if evict == id {
			continue
		}
		if c, ok := p.covers[evict]; ok {
			p.coverBytes -= len(c.data)
			delete(p.covers, evict)
		}
	}
}

func (p *Player) extractCoverFFmpeg(id int64, absPath string) (cachedCover, bool) {
	ctx, cancel := context.WithTimeout(p.ctx, 8*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ffmpeg",
		"-v", "error", "-i", absPath,
		"-an", "-vframes", "1",
		"-vf", "scale='min(480,iw)':-2",
		"-f", "image2pipe", "-vcodec", "mjpeg", "pipe:1",
	)
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil || out.Len() == 0 || out.Len() > 4<<20 {
		return cachedCover{}, false
	}
	c := cachedCover{data: out.Bytes(), mime: "image/jpeg"}
	p.putCover(id, c.data, c.mime)
	return c, true
}

func (p *Player) pruneBufferLRU(keep map[string]bool) {
	entries, err := os.ReadDir(p.cfg.BufferDir)
	if err != nil {
		return
	}
	type item struct {
		name    string
		size    int64
		modTime time.Time
	}
	var (
		total int64
		items []item
	)
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if strings.HasSuffix(name, ".part") {
			if fi, err := e.Info(); err == nil && time.Since(fi.ModTime()) > 10*time.Minute {
				_ = os.Remove(filepath.Join(p.cfg.BufferDir, name))
			}
			continue
		}
		fi, err := e.Info()
		if err != nil {
			continue
		}
		total += fi.Size()
		items = append(items, item{name: name, size: fi.Size(), modTime: fi.ModTime()})
	}
	maxBytes := p.cfg.CacheMaxBytes
	if maxBytes <= 0 || total <= maxBytes {
		return
	}
	sort.Slice(items, func(i, j int) bool { return items[i].modTime.Before(items[j].modTime) })
	for _, it := range items {
		if total <= maxBytes {
			break
		}
		if keep != nil && keep[it.name] {
			continue
		}
		if os.Remove(filepath.Join(p.cfg.BufferDir, it.name)) == nil {
			total -= it.size
		}
	}
}

func (p *Player) bufKeepSetLocked() map[string]bool {
	keep := map[string]bool{}
	var ids []int64
	if p.current != nil {
		ids = append(ids, p.current.ID)
	}
	if p.upcomingID > 0 {
		ids = append(ids, p.upcomingID)
	}
	if len(p.requests) > 0 {
		ids = append(ids, p.requests[0])
	}
	if len(p.history) > 0 {
		ids = append(ids, p.history[len(p.history)-1])
	}
	for _, id := range ids {
		if t, err := p.store.GetTrack(id); err == nil {
			keep[p.bufFileName(t)] = true
		}
	}
	return keep
}

func (p *Player) pushHistoryLocked(id int64) {
	if id <= 0 {
		return
	}
	p.history = append(p.history, id)
	if len(p.history) > maxHistory {
		p.history = p.history[len(p.history)-maxHistory:]
	}
}

func (p *Player) removeIDFromRequestsLocked(id int64) {
	out := p.requests[:0]
	for _, rid := range p.requests {
		if rid != id {
			out = append(out, rid)
		}
	}
	p.requests = out
}

// pickRandomTrackID chooses a random track from the library, preferring tracks
// not currently playing and not in recent history.
func (p *Player) pickRandomTrackID(curID int64, hist []int64) int64 {
	tracks, err := p.store.ListTracks()
	if err != nil || len(tracks) == 0 {
		return 0
	}
	if len(tracks) == 1 {
		return tracks[0].ID
	}
	recent := make(map[int64]bool, len(hist)+1)
	if curID > 0 {
		recent[curID] = true
	}
	for _, hid := range hist {
		recent[hid] = true
	}
	var pool []int64
	for _, t := range tracks {
		if !recent[t.ID] {
			pool = append(pool, t.ID)
		}
	}
	if len(pool) == 0 {
		for _, t := range tracks {
			if t.ID != curID {
				pool = append(pool, t.ID)
			}
		}
	}
	if len(pool) == 0 {
		return tracks[0].ID
	}
	return pool[rand.IntN(len(pool))]
}

func (p *Player) resolveNextIDLocked() int64 {
	if len(p.requests) > 0 {
		return p.requests[0]
	}
	return p.upcomingID
}

func (p *Player) scheduleAdvanceLocked(dur float64) {
	if p.advanceTmr != nil {
		p.advanceTmr.Stop()
		p.advanceTmr = nil
	}
	p.advanceGen++
	gen := p.advanceGen
	if dur <= 0 {
		return
	}
	wait := time.Duration(dur*1000)*time.Millisecond + 400*time.Millisecond
	p.advanceTmr = time.AfterFunc(wait, func() {
		p.mu.Lock()
		stillValid := p.advanceGen == gen && p.status == "play" && !p.loading
		p.mu.Unlock()
		if stillValid {
			p.Next()
		}
	})
}

func (p *Player) playTrack(trackID int64, pushOldToHistory bool) {
	if trackID <= 0 {
		return
	}
	p.mu.Lock()
	p.playGen++
	gen := p.playGen
	p.loading = true
	var oldID int64
	hadCurrent := p.current != nil
	if hadCurrent {
		oldID = p.current.ID
	}
	p.mu.Unlock()

	t, err := p.store.GetTrack(trackID)
	if err != nil {
		log.Printf("track #%d missing: %v", trackID, err)
		p.finishLoadError(gen)
		return
	}

	name := p.bufFileName(t)
	abs := filepath.Join(p.cfg.BufferDir, name)
	fi, statErr := os.Stat(abs)
	alreadyBuffered := statErr == nil && fi.Size() > 0

	if !alreadyBuffered {
		p.mu.Lock()
		if p.playGen != gen {
			p.mu.Unlock()
			return
		}
		// Keep current track playing while waiting for the next track from Telegram!
		if hadCurrent {
			p.loadingNext = true
		} else {
			p.status = "loading"
		}
		p.mu.Unlock()
		p.broadcastRadio()

		ctx, cancel := context.WithTimeout(p.ctx, 2*time.Minute)
		relName, err := p.ensureBuffered(ctx, t)
		cancel()
		if err != nil {
			log.Printf("buffer track #%d failed: %v", trackID, err)
			p.finishLoadError(gen)
			return
		}
		name = relName
		abs = filepath.Join(p.cfg.BufferDir, name)
	} else {
		now := time.Now()
		_ = os.Chtimes(abs, now, now)
	}

	if fresh, err := p.store.GetTrack(trackID); err == nil {
		t = fresh
	}
	if t.Duration <= 0 {
		if dur := p.probeDurationFFmpeg(abs); dur > 0 {
			t.Duration = dur
			_ = p.store.UpdateMetadata(trackID, "", "", "", dur)
		}
	}
	if _, ok := p.getCoverMem(trackID); !ok {
		p.extractCoverFFmpeg(trackID, abs)
	}

	p.mu.Lock()
	if p.playGen != gen {
		p.mu.Unlock()
		return
	}
	p.loading = false
	p.loadingNext = false
	if pushOldToHistory && oldID > 0 && oldID != trackID {
		p.pushHistoryLocked(oldID)
	}
	p.current = &t
	p.duration = t.Duration
	p.pausedAtSec = 0
	if p.hasListeners() {
		p.status = "play"
		p.startedAt = time.Now()
		p.scheduleAdvanceLocked(t.Duration)
	} else {
		p.status = "stop"
		p.startedAt = time.Time{}
	}
	if p.upcomingID == trackID {
		p.upcomingID = 0
	}
	p.saveStateLocked()
	keep := p.bufKeepSetLocked()
	p.mu.Unlock()

	p.pruneBufferLRU(keep)
	p.broadcastRadio()
	go p.prefetchNext()
}

func (p *Player) finishLoadError(gen uint64) {
	p.mu.Lock()
	if p.playGen != gen {
		p.mu.Unlock()
		return
	}
	p.loading = false
	p.loadingNext = false
	if p.current == nil {
		p.status = "stop"
		if p.advanceTmr != nil {
			p.advanceTmr.Stop()
			p.advanceTmr = nil
		}
	}
	p.mu.Unlock()
	p.broadcastRadio()
}

func (p *Player) prefetchNext() {
	p.mu.Lock()
	var targets []int64
	if len(p.requests) > 0 {
		for i := 0; i < len(p.requests) && i < 2; i++ {
			targets = append(targets, p.requests[i])
		}
	} else {
		if p.upcomingID > 0 {
			targets = append(targets, p.upcomingID)
		} else {
			var curID int64
			if p.current != nil {
				curID = p.current.ID
			}
			histCopy := append([]int64(nil), p.history...)
			p.mu.Unlock()
			picked := p.pickRandomTrackID(curID, histCopy)
			p.mu.Lock()
			if len(p.requests) > 0 {
				for i := 0; i < len(p.requests) && i < 2; i++ {
					targets = append(targets, p.requests[i])
				}
			} else if picked > 0 {
				p.upcomingID = picked
				targets = append(targets, picked)
			}
		}
	}
	p.mu.Unlock()
	if len(targets) == 0 {
		return
	}

	changed := false
	for i, tid := range targets {
		t, err := p.store.GetTrack(tid)
		if err != nil {
			continue
		}
		ctx, cancel := context.WithTimeout(p.ctx, 2*time.Minute)
		relNext, err := p.ensureBuffered(ctx, t)
		cancel()
		if err != nil {
			log.Printf("prefetch track #%d failed: %v", tid, err)
			continue
		}
		if _, ok := p.getCoverMem(tid); !ok {
			p.extractCoverFFmpeg(tid, filepath.Join(p.cfg.BufferDir, relNext))
		}
		if i == 0 {
			changed = true
		}
	}

	p.mu.Lock()
	keep := p.bufKeepSetLocked()
	p.mu.Unlock()
	p.pruneBufferLRU(keep)
	if changed {
		p.broadcastRadio()
	}
}

func (p *Player) Next() {
	p.mu.Lock()
	var nextID int64
	if len(p.requests) > 0 {
		nextID = p.requests[0]
		p.requests = p.requests[1:]
	} else if p.upcomingID > 0 {
		nextID = p.upcomingID
		p.upcomingID = 0
	} else {
		var curID int64
		if p.current != nil {
			curID = p.current.ID
		}
		histCopy := append([]int64(nil), p.history...)
		p.mu.Unlock()
		nextID = p.pickRandomTrackID(curID, histCopy)
		if nextID <= 0 {
			return
		}
		p.playTrack(nextID, true)
		return
	}
	p.saveStateLocked()
	p.mu.Unlock()
	p.playTrack(nextID, true)
}

const prevRestartThresholdSec = 3.0

func (p *Player) Prev() {
	p.mu.Lock()
	if p.current == nil {
		p.mu.Unlock()
		return
	}
	var elapsed float64
	if p.status == "play" && !p.startedAt.IsZero() {
		elapsed = time.Since(p.startedAt).Seconds()
	} else {
		elapsed = p.pausedAtSec
	}
	// Standard 3s rule (Apple Music / Spotify / Media3 DEFAULT_MAX_SEEK_TO_PREVIOUS_POSITION_MS):
	// > 3s restarts current track from 0:00; <= 3s (with history) skips back to the previous track.
	if elapsed > prevRestartThresholdSec || len(p.history) == 0 {
		p.pausedAtSec = 0
		if p.status == "play" {
			p.startedAt = time.Now()
			p.scheduleAdvanceLocked(p.duration)
		}
		p.saveStateLocked()
		p.mu.Unlock()
		p.broadcastRadio()
		return
	}
	targetID := p.history[len(p.history)-1]
	p.history = p.history[:len(p.history)-1]
	// Put the song we jumped back from right at the front of requests.
	p.requests = append([]int64{p.current.ID}, p.requests...)
	p.saveStateLocked()
	p.mu.Unlock()
	p.playTrack(targetID, false)
}

func (p *Player) RequestTrack(id int64) {
	if id <= 0 {
		return
	}
	p.mu.Lock()
	shouldStart := p.current == nil && !p.loading
	if !shouldStart {
		// Strictly FIFO at the tail of requests (A -> B -> C).
		p.requests = append(p.requests, id)
		p.saveStateLocked()
	}
	p.mu.Unlock()
	if shouldStart {
		go p.playTrack(id, false)
		return
	}
	p.broadcastRadio()
	go p.prefetchNext()
}

func (p *Player) JumpToTrack(id int64) {
	if id <= 0 {
		return
	}
	p.mu.Lock()
	p.removeIDFromRequestsLocked(id)
	p.saveStateLocked()
	p.mu.Unlock()
	go p.playTrack(id, true)
}

func (p *Player) RemoveRequestPos(pos int) {
	p.mu.Lock()
	if pos < 0 || pos >= len(p.requests) {
		p.mu.Unlock()
		return
	}
	p.requests = append(p.requests[:pos], p.requests[pos+1:]...)
	p.saveStateLocked()
	p.mu.Unlock()
	p.broadcastRadio()
	go p.prefetchNext()
}

func (p *Player) SetPaused(paused bool) {
	if !paused {
		p.resumeFromIdle()
	}
}

func (p *Player) Snapshot() RadioSnapshot {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now()
	var (
		startedMs int64
		elapsed   float64
	)
	if p.status == "play" && !p.startedAt.IsZero() {
		startedMs = p.startedAt.UnixMilli()
		elapsed = now.Sub(p.startedAt).Seconds()
		if p.duration > 0 && elapsed > p.duration {
			elapsed = p.duration
		}
		if elapsed < 0 {
			elapsed = 0
		}
	} else if p.pausedAtSec > 0 {
		elapsed = p.pausedAtSec
	}
	snap := RadioSnapshot{
		Status:      p.status,
		LoadingNext: p.loadingNext,
		StartedAtMs: startedMs,
		Elapsed:     elapsed,
		Duration:    p.duration,
		ServerNowMs: now.UnixMilli(),
	}
	if p.current != nil {
		t := p.current.withURLs()
		t.LikedBy = p.store.TrackLikes(t.ID)
		snap.Track = &t
	}
	if nextID := p.resolveNextIDLocked(); nextID > 0 {
		if nt, err := p.store.GetTrack(nextID); err == nil {
			ntu := nt.withURLs()
			snap.NextTrack = &ntu
		}
	}
	return snap
}

func (p *Player) getCoverMem(id int64) (cachedCover, bool) {
	p.coverMu.Lock()
	defer p.coverMu.Unlock()
	c, ok := p.covers[id]
	return c, ok
}

func (p *Player) handleAudio(w http.ResponseWriter, r *http.Request, id int64) {
	t, err := p.store.GetTrack(id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	relName, err := p.ensureBuffered(r.Context(), t)
	if err != nil {
		log.Printf("audio fetch failed for track #%d: %v", id, err)
		http.Error(w, "audio unavailable", http.StatusBadGateway)
		return
	}
	abs := filepath.Join(p.cfg.BufferDir, relName)
	f, err := os.Open(abs)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", audioContentType(t))
	w.Header().Set("Cache-Control", "private, max-age=86400")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, relName, fi.ModTime(), f)
}

func (p *Player) handleCover(w http.ResponseWriter, r *http.Request, id int64) {
	if c, ok := p.getCoverMem(id); ok {
		w.Header().Set("Content-Type", c.mime)
		w.Header().Set("Cache-Control", "public, max-age=86400")
		_, _ = w.Write(c.data)
		return
	}
	t, err := p.store.GetTrack(id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	abs := filepath.Join(p.cfg.BufferDir, p.bufFileName(t))
	if _, err := os.Stat(abs); err == nil {
		if c, ok := p.extractCoverFFmpeg(id, abs); ok {
			w.Header().Set("Content-Type", c.mime)
			w.Header().Set("Cache-Control", "public, max-age=86400")
			_, _ = w.Write(c.data)
			return
		}
	}
	http.NotFound(w, r)
}

func (p *Player) handleLyrics(w http.ResponseWriter, r *http.Request, id int64) {
	t, err := p.store.GetTrack(id)
	if err != nil || strings.TrimSpace(t.LyricsText) == "" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "private, max-age=3600")
	_, _ = w.Write([]byte(t.LyricsText))
}

func (p *Player) handleLibrary(w http.ResponseWriter, r *http.Request) {
	tracks, err := p.store.ListTracks()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "db error"})
		return
	}
	q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	out := make([]Track, 0, len(tracks))
	for _, t := range tracks {
		if q != "" {
			hay := strings.ToLower(t.Title + " " + t.Artist + " " + t.Album + " " + t.FileName)
			if !strings.Contains(hay, q) {
				continue
			}
		}
		out = append(out, t.withURLs())
	}
	writeJSON(w, http.StatusOK, map[string]any{"tracks": out})
}

func (p *Player) handleQueue(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	histIDs := append([]int64(nil), p.history...)
	reqIDs := append([]int64(nil), p.requests...)
	var curTrack *Track
	if p.current != nil {
		cp := p.current.withURLs()
		cp.LikedBy = p.store.TrackLikes(cp.ID)
		curTrack = &cp
	}
	p.mu.Unlock()

	history := make([]Track, 0, len(histIDs))
	for _, id := range histIDs {
		if t, err := p.store.GetTrack(id); err == nil {
			history = append(history, t.withURLs())
		}
	}
	requests := make([]Track, 0, len(reqIDs))
	for _, id := range reqIDs {
		if t, err := p.store.GetTrack(id); err == nil {
			requests = append(requests, t.withURLs())
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"history":  history,
		"current":  curTrack,
		"requests": requests,
	})
}

func (p *Player) handleMessages(w http.ResponseWriter, r *http.Request) {
	beforeID, _ := strconv.ParseInt(r.URL.Query().Get("before"), 10, 64)
	msgs, err := p.store.RecentMessages(80, beforeID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "db error"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"messages": msgs})
}

func (p *Player) handleWS(w http.ResponseWriter, r *http.Request, user User) {
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify: false,
	})
	if err != nil {
		return
	}
	conn.SetReadLimit(16 << 10)

	c := &wsClient{conn: conn, user: user, send: make(chan []byte, 32)}
	p.wsMu.Lock()
	p.clients[c] = struct{}{}
	p.wsMu.Unlock()

	defer func() {
		p.wsMu.Lock()
		delete(p.clients, c)
		empty := len(p.clients) == 0
		p.wsMu.Unlock()
		close(c.send)
		_ = conn.Close(websocket.StatusNormalClosure, "")
		if empty {
			p.pauseForIdle()
		} else {
			p.broadcastPresence()
		}
	}()

	go func() {
		for data := range c.send {
			ctx, cancel := context.WithTimeout(p.ctx, 8*time.Second)
			err := conn.Write(ctx, websocket.MessageText, data)
			cancel()
			if err != nil {
				return
			}
		}
	}()

	msgs, _ := p.store.RecentMessages(80, 0)
	p.resumeFromIdle()
	p.enqueueJSON(c, wsEnvelope{
		Type:        "hello",
		Me:          &user,
		Radio:       p.Snapshot(),
		Members:     p.members(),
		Messages:    msgs,
		ServerNowMs: time.Now().UnixMilli(),
	})
	p.broadcastPresence()

	for {
		_, data, err := conn.Read(r.Context())
		if err != nil {
			return
		}
		var in struct {
			Type    string `json:"type"`
			Body    string `json:"body"`
			Action  string `json:"action"`
			TrackID int64  `json:"track_id"`
			Pos     int    `json:"pos"`
			T0      int64  `json:"t0"`
		}
		if err := json.Unmarshal(data, &in); err != nil {
			continue
		}
		switch in.Type {
		case "ping":
			p.enqueueJSON(c, wsEnvelope{
				Type:        "pong",
				ClientT0:    in.T0,
				ServerNowMs: time.Now().UnixMilli(),
			})
		case "chat":
			body := strings.TrimSpace(in.Body)
			if body == "" || len([]rune(body)) > 2000 {
				continue
			}
			saved, err := p.store.SaveMessage(ChatMessage{
				UserID:      user.ID,
				UserName:    user.Name,
				UserPicture: user.Picture,
				Kind:        "chat",
				Body:        body,
			})
			if err == nil {
				p.broadcast(wsEnvelope{Type: "message", Radio: p.Snapshot(), Message: &saved})
			}
		case "player":
			switch in.Action {
			case "next":
				go p.Next()
			case "prev":
				go p.Prev()
			case "request":
				p.RequestTrack(in.TrackID)
			case "play_track":
				p.JumpToTrack(in.TrackID)
			case "remove_pos":
				p.RemoveRequestPos(in.Pos)
			case "toggle_like":
				if in.TrackID > 0 {
					if likedBy, err := p.store.ToggleLike(in.TrackID, user.ID); err == nil {
						p.mu.Lock()
						if p.current != nil && p.current.ID == in.TrackID {
							p.current.LikedBy = likedBy
						}
						p.mu.Unlock()
						p.broadcast(wsEnvelope{
							Type:    "likes",
							Radio:   p.Snapshot(),
							TrackID: in.TrackID,
							LikedBy: likedBy,
						})
					}
				}
			}
		}
	}
}

func (p *Player) members() []User {
	p.wsMu.RLock()
	defer p.wsMu.RUnlock()
	seen := map[string]struct{}{}
	out := make([]User, 0, len(p.clients))
	for c := range p.clients {
		if _, ok := seen[c.user.ID]; ok {
			continue
		}
		seen[c.user.ID] = struct{}{}
		out = append(out, c.user)
	}
	return out
}

func (p *Player) enqueueJSON(c *wsClient, env wsEnvelope) {
	b, err := json.Marshal(env)
	if err != nil {
		return
	}
	select {
	case c.send <- b:
	default:
	}
}

func (p *Player) broadcast(env wsEnvelope) {
	b, err := json.Marshal(env)
	if err != nil {
		return
	}
	p.wsMu.RLock()
	defer p.wsMu.RUnlock()
	for c := range p.clients {
		select {
		case c.send <- b:
		default:
		}
	}
}

func (p *Player) broadcastRadio() {
	p.broadcast(wsEnvelope{Type: "radio", Radio: p.Snapshot()})
}

func (p *Player) broadcastPresence() {
	p.broadcast(wsEnvelope{Type: "presence", Radio: p.Snapshot(), Members: p.members()})
}
