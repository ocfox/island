package main

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"
)

func (p *Player) handleStream(w http.ResponseWriter, r *http.Request, id int64) {
	t, err := p.store.GetTrack(id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	var startSec float64
	if raw := strings.TrimSpace(r.URL.Query().Get("start")); raw != "" {
		if v, err := strconv.ParseFloat(raw, 64); err == nil && v >= 0.5 {
			startSec = v
		}
	}
	if t.Duration > 1 && startSec > t.Duration-1 {
		startSec = t.Duration - 1
	}

	mime, ffmpegFmt, flags := streamFormat(t)

	// Fast path (normal track switch & preload): serve pre-remuxed lossless stream file directly
	// with zero ffmpeg processes and minimal CPU/RAM overhead on 1-vCPU hosts.
	if startSec == 0 {
		streamName, err := p.ensureStreamFile(r.Context(), t)
		if err != nil {
			log.Printf("stream cache failed for track #%d: %v", id, err)
			http.Error(w, "audio unavailable", http.StatusBadGateway)
			return
		}
		f, err := os.Open(filepath.Join(p.cfg.BufferDir, streamName))
		if err != nil {
			http.NotFound(w, r)
			return
		}
		defer f.Close()
		var modTime time.Time
		if fi, err := f.Stat(); err == nil {
			modTime = fi.ModTime()
		}
		// Never return 304 for Range requests so MSE prefix/suffix splicing always gets 206.
		if r.Header.Get("Range") != "" {
			r.Header.Del("If-None-Match")
			r.Header.Del("If-Modified-Since")
		}
		w.Header().Set("Content-Type", mime)
		w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Stream-Start", "0")
		http.ServeContent(w, r, streamName, modTime, f)
		return
	}

	// Mid-track join / large drift seek path: live lossless remux starting at `?start=<sec>`.
	relName, err := p.ensureBuffered(r.Context(), t)
	if err != nil {
		log.Printf("stream buffer failed for track #%d: %v", id, err)
		http.Error(w, "audio unavailable", http.StatusBadGateway)
		return
	}
	abs := filepath.Join(p.cfg.BufferDir, relName)

	args := []string{"-hide_banner", "-loglevel", "error", "-ss", strconv.FormatFloat(startSec, 'f', 2, 64)}
	args = append(args, "-i", abs, "-vn", "-c:a", "copy", "-f", ffmpegFmt)
	args = append(args, flags...)
	args = append(args, "pipe:1")

	cmd := exec.CommandContext(r.Context(), "ffmpeg", args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		http.Error(w, "stream init failed", http.StatusInternalServerError)
		return
	}
	if err := cmd.Start(); err != nil {
		log.Printf("ffmpeg start failed for track #%d: %v", id, err)
		http.Error(w, "stream init failed", http.StatusInternalServerError)
		return
	}
	defer func() {
		_ = cmd.Wait()
	}()

	w.Header().Set("Content-Type", mime)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Stream-Start", strconv.FormatFloat(startSec, 'f', 2, 64))
	w.WriteHeader(http.StatusOK)

	flusher, canFlush := w.(http.Flusher)
	buf := make([]byte, 32*1024)
	for {
		n, rErr := stdout.Read(buf)
		if n > 0 {
			if _, wErr := w.Write(buf[:n]); wErr != nil {
				return
			}
			if canFlush {
				flusher.Flush()
			}
		}
		if rErr != nil {
			if rErr != io.EOF && r.Context().Err() == nil {
				log.Printf("stream read error for track #%d: %v", id, rErr)
			}
			return
		}
	}
}

func (p *Player) handleCover(w http.ResponseWriter, r *http.Request, id int64) {
	// Prefer official HD cover overrides in <DataDir>/covers/<id>.jpg (no Telegram re-upload needed).
	override := filepath.Join(p.cfg.DataDir, "covers", strconv.FormatInt(id, 10)+".jpg")
	if fi, err := os.Stat(override); err == nil && fi.Size() > 0 {
		if f, err := os.Open(override); err == nil {
			defer f.Close()
			w.Header().Set("Content-Type", "image/jpeg")
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			http.ServeContent(w, r, fi.Name(), fi.ModTime(), f)
			return
		}
	}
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
	tracks, err := p.store.ListVisibleTracks()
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
		p.wsMu.Unlock()
		close(c.send)
		_ = conn.Close(websocket.StatusNormalClosure, "")
		p.broadcastPresence()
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
			Action    string `json:"action"`
			TrackID   int64  `json:"track_id"`
			Pos       int    `json:"pos"`
			ForcePrev bool   `json:"force_prev"`
			Station   string `json:"station"`
			T0        int64  `json:"t0"`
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
				go p.Prev(in.ForcePrev)
			case "set_station":
				p.SetStation(in.Station)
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
