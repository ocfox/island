package main

import (
	"context"
	"log"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/coder/websocket"
)

const (
	maxHistory              = 20
	prevRestartThresholdSec = 3.0
)

type RadioSnapshot struct {
	Status      string        `json:"status"` // "play" | "stop" | "loading"
	LoadingNext bool          `json:"loading_next,omitempty"`
	StartedAtMs int64         `json:"started_at_ms"`
	Elapsed     float64       `json:"elapsed"`
	Duration    float64       `json:"duration"`
	ServerNowMs int64         `json:"server_now_ms"`
	Station     string        `json:"station"`
	Stations    []StationInfo `json:"stations,omitempty"`
	Track       *Track        `json:"track,omitempty"`
	NextTrack   *Track        `json:"next_track,omitempty"`
	HistoryIDs  []int64       `json:"history_ids"`
	RequestIDs  []int64       `json:"request_ids"`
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

type Player struct {
	cfg   Config
	store *Store
	tg    *TGClient

	mu          sync.Mutex
	loadingNext bool
	startedAt   time.Time
	duration    float64
	history     []int64 // oldest -> newest, capped at maxHistory
	requests     []int64       // strictly FIFO up-next requests (A -> B -> C)
	upcomingID   int64         // pre-picked next track ID when requests is empty
	station      string        // active radio station ("all" or stationDefs ID)
	stationInfos []StationInfo // cached counts rebuilt on startup / track add / delete
	current      *Track
	loading     bool
	playGen     uint64
	advanceGen  uint64
	advanceTmr  *time.Timer

	bufMu        sync.Mutex
	bufFlight    map[int64]*bufCall
	streamFlight map[int64]*bufCall
	bufUsed      map[string]time.Time
	warmCh       chan int64
	loudCh       chan int64

	coverMu    sync.Mutex
	covers     map[int64]cachedCover
	coverOrder []int64
	coverBytes int

	wsMu    sync.RWMutex
	clients map[*wsClient]struct{}

	ctx context.Context
}

func newPlayer(ctx context.Context, cfg Config, store *Store) *Player {
	p := &Player{
		cfg:       cfg,
		store:     store,
		bufFlight:    map[int64]*bufCall{},
		streamFlight: map[int64]*bufCall{},
		bufUsed:      map[string]time.Time{},
		warmCh:       make(chan int64, 2048),
		loudCh:       make(chan int64, 2048),
		covers:       map[int64]cachedCover{},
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
	p.station = normalizeStationID(p.store.GetKV("station"))
	p.rebuildStationCacheLocked()
}

func (p *Player) rebuildStationCacheLocked() {
	tracks, err := p.store.ListTracks()
	if err != nil {
		return
	}
	p.stationInfos = buildStationInfos(tracks)
}

func (p *Player) saveStateLocked() {
	_ = p.store.SetJSON("history_ids", p.history)
	_ = p.store.SetJSON("request_ids", p.requests)
	_ = p.store.SetKV("station", normalizeStationID(p.station))
	var cid int64
	if p.current != nil {
		cid = p.current.ID
	}
	_ = p.store.SetKV("current_track_id", strconv.FormatInt(cid, 10))
}

// statusLocked derives the public playback status from authoritative state so they can never drift.
func (p *Player) statusLocked() string {
	if p.current != nil {
		return "play"
	}
	if p.loading {
		return "loading"
	}
	return "stop"
}

func (p *Player) resumeFromIdle() {
	p.mu.Lock()
	if p.loading || (p.current != nil && !p.startedAt.IsZero()) {
		p.mu.Unlock()
		return
	}
	if p.current != nil {
		p.startedAt = time.Now()
		p.scheduleAdvanceLocked(p.duration)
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
	go p.loudnessWorker()
	// Run continuously 24/7 as a real radio station even with zero connected listeners.
	if p.current != nil {
		p.resumeFromIdle()
	} else {
		go p.Next()
	}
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

func (p *Player) OnTrackDeleted(t Track) {
	abs := filepath.Join(p.cfg.BufferDir, p.bufFileName(t))
	_ = os.Remove(abs)
	_ = os.Remove(abs + ".part")
	sAbs := filepath.Join(p.cfg.BufferDir, p.streamFileName(t))
	_ = os.Remove(sAbs)
	_ = os.Remove(sAbs + ".part")

	p.coverMu.Lock()
	if c, ok := p.covers[t.ID]; ok {
		p.coverBytes -= len(c.data)
		delete(p.covers, t.ID)
	}
	p.coverMu.Unlock()

	p.mu.Lock()
	// Remove from history, requests, and upcomingID.
	outHist := p.history[:0]
	for _, hid := range p.history {
		if hid != t.ID {
			outHist = append(outHist, hid)
		}
	}
	p.history = outHist
	p.removeIDFromRequestsLocked(t.ID)
	if p.upcomingID == t.ID {
		p.upcomingID = 0
	}
	wasCurrent := p.current != nil && p.current.ID == t.ID
	if wasCurrent {
		p.current = nil
		p.duration = 0
		p.startedAt = time.Time{}
		if p.advanceTmr != nil {
			p.advanceTmr.Stop()
			p.advanceTmr = nil
		}
		p.advanceGen++
	}
	p.rebuildStationCacheLocked()
	p.saveStateLocked()
	p.mu.Unlock()

	p.broadcast(wsEnvelope{Type: "track_deleted", TrackID: t.ID})
	if wasCurrent {
		go p.Next()
	} else {
		p.broadcastRadio()
	}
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

// pickRandomTrackID chooses a random visible track matching the active station bitmask,
// preferring tracks not currently playing and not in recent history.
func (p *Player) pickRandomTrackID(curID int64, hist []int64) int64 {
	all, err := p.store.ListVisibleTracks()
	if err != nil || len(all) == 0 {
		return 0
	}
	p.mu.Lock()
	bit := stationBit(p.station)
	p.mu.Unlock()
	tracks := all
	if bit != 0 {
		filtered := make([]Track, 0, len(all))
		for _, t := range all {
			if computeStationMask(t.Genres)&bit != 0 {
				filtered = append(filtered, t)
			}
		}
		if len(filtered) > 0 {
			tracks = filtered
		}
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

// SetStation tunes the shared radio room to a new station:
// keeps the current track playing, clears pending manual requests, and immediately
// re-picks & prefetches the next track from the new station pool.
func (p *Player) SetStation(stationID string) {
	next := normalizeStationID(stationID)
	p.mu.Lock()
	p.station = next
	p.requests = nil
	p.upcomingID = 0
	p.saveStateLocked()
	p.mu.Unlock()
	p.broadcastRadio()
	go p.prefetchNext()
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
		stillValid := p.advanceGen == gen && p.current != nil && !p.loading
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
		// Keep current track playing while waiting for the next track from Telegram.
		if hadCurrent {
			p.loadingNext = true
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
		p.touchBuffer(name)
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
	p.startedAt = time.Now()
	p.scheduleAdvanceLocked(t.Duration)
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
	needRetry := p.current == nil
	if p.current == nil {
		p.startedAt = time.Time{}
		if p.advanceTmr != nil {
			p.advanceTmr.Stop()
			p.advanceTmr = nil
		}
	}
	p.mu.Unlock()
	p.broadcastRadio()
	if needRetry {
		time.AfterFunc(5*time.Second, func() {
			if p.ctx.Err() != nil {
				return
			}
			p.mu.Lock()
			stillStopped := p.playGen == gen && p.current == nil && !p.loading
			p.mu.Unlock()
			if stillStopped {
				go p.Next()
			}
		})
	}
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
		if err == nil {
			_, _ = p.ensureStreamFile(ctx, t)
		}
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

func (p *Player) Prev(forcePrev bool) {
	p.mu.Lock()
	if p.current == nil {
		p.mu.Unlock()
		return
	}
	var elapsed float64
	if !p.startedAt.IsZero() {
		elapsed = time.Since(p.startedAt).Seconds()
	}
	// Standard 3s rule (Apple Music / Spotify / Media3 DEFAULT_MAX_SEEK_TO_PREVIOUS_POSITION_MS):
	// > 3s restarts current track from 0:00; <= 3s (with history) skips back to the previous track.
	// Honor forcePrev captured at click time so WS latency cannot flip a skip-back into a restart.
	if (!forcePrev && elapsed > prevRestartThresholdSec) || len(p.history) == 0 {
		p.startedAt = time.Now()
		p.scheduleAdvanceLocked(p.duration)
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
	if p.current != nil && !p.startedAt.IsZero() {
		startedMs = p.startedAt.UnixMilli()
		elapsed = now.Sub(p.startedAt).Seconds()
		if p.duration > 0 && elapsed > p.duration {
			elapsed = p.duration
		}
		if elapsed < 0 {
			elapsed = 0
		}
	}
	histCopy := make([]int64, len(p.history))
	copy(histCopy, p.history)
	reqCopy := make([]int64, len(p.requests))
	copy(reqCopy, p.requests)
	stationsCopy := make([]StationInfo, len(p.stationInfos))
	copy(stationsCopy, p.stationInfos)
	snap := RadioSnapshot{
		Status:      p.statusLocked(),
		LoadingNext: p.loadingNext,
		StartedAtMs: startedMs,
		Elapsed:     elapsed,
		Duration:    p.duration,
		ServerNowMs: now.UnixMilli(),
		Station:     normalizeStationID(p.station),
		Stations:    stationsCopy,
		HistoryIDs:  histCopy,
		RequestIDs:  reqCopy,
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
