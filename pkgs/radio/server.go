package main

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"
)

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
	// Use immutable track creation time (player.go touches mtime via os.Chtimes for LRU)
	// and an explicit ETag so Range merging (If-Range) and browser disk cache never churn.
	modTime := fi.ModTime()
	if t.CreatedAt > 0 {
		modTime = time.Unix(t.CreatedAt, 0)
	}
	// Go's http.ServeContent returns 304 for Range requests that also carry If-None-Match
	// or If-Modified-Since; Chromium loops retrying 304 on partial media responses.
	// Keep If-Range (the proper Range validator) and allow 304 only on full (non-Range) GETs.
	if r.Header.Get("Range") != "" {
		r.Header.Del("If-None-Match")
		r.Header.Del("If-Modified-Since")
	}
	w.Header().Set("Content-Type", audioContentType(t))
	w.Header().Set("Cache-Control", "private, max-age=86400")
	w.Header().Set("ETag", `"`+strconv.FormatInt(t.ID, 10)+`-`+strconv.FormatInt(fi.Size(), 10)+`"`)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, relName, modTime, f)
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
