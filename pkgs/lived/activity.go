package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

const suspendGapThresholdMs = 10_000

type ActivityTracker struct {
	agentID string
	nowFn   func() int64

	mu           sync.Mutex
	hasFocus     bool
	appID        string
	title        string
	workspace    string
	inputIdle    bool
	screenOn     bool
	locked       bool
	media        *MediaInfo
	appFocusMs   map[string]int64
	appActiveMs  map[string]int64
	lastUpdateMs int64
}

func NewActivityTracker(agentID string) *ActivityTracker {
	nowMs := time.Now().UnixMilli()
	return &ActivityTracker{
		agentID:      agentID,
		nowFn:        func() int64 { return time.Now().UnixMilli() },
		screenOn:     true,
		appFocusMs:   make(map[string]int64),
		appActiveMs:  make(map[string]int64),
		lastUpdateMs: nowMs,
	}
}

func (t *ActivityTracker) isIdleLocked() bool {
	return t.inputIdle || !t.screenOn || t.locked
}

func (t *ActivityTracker) updateTimeLocked(nowMs int64) {
	if t.lastUpdateMs == 0 {
		t.lastUpdateMs = nowMs
		return
	}
	if nowMs <= t.lastUpdateMs {
		return
	}
	dt := nowMs - t.lastUpdateMs
	t.lastUpdateMs = nowMs

	if t.hasFocus && t.appID != "" {
		t.appFocusMs[t.appID] += dt
		if !t.isIdleLocked() {
			t.appActiveMs[t.appID] += dt
		}
	}
}

func (t *ActivityTracker) ObserveFocus(appID, title, workspace string, screenOn, locked bool) {
	t.mu.Lock()
	defer t.mu.Unlock()

	nowMs := t.nowFn()
	t.updateTimeLocked(nowMs)

	t.hasFocus = appID != "" || title != "" || workspace != ""
	t.appID = appID
	t.title = title
	t.workspace = workspace
	t.screenOn = screenOn
	t.locked = locked
}

func (t *ActivityTracker) ObserveIdle(isIdle bool) {
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.inputIdle == isIdle {
		return
	}
	t.updateTimeLocked(t.nowFn())
	t.inputIdle = isIdle
}

func (t *ActivityTracker) ObserveMedia(media *MediaInfo) {
	t.mu.Lock()
	defer t.mu.Unlock()

	if media != nil && media.Playing && media.PlayerName != "" {
		copied := *media
		t.media = &copied
	} else {
		t.media = nil
	}
}

func (t *ActivityTracker) HandleSuspendGap(lastHeartbeatMs, nowMs int64) {
	t.mu.Lock()
	defer t.mu.Unlock()

	if lastHeartbeatMs > t.lastUpdateMs {
		t.updateTimeLocked(lastHeartbeatMs)
	}
	t.lastUpdateMs = nowMs
}

func (t *ActivityTracker) StartHeartbeat(stopCh <-chan struct{}) {
	go func() {
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		lastHeartbeatMs := t.nowFn()
		for {
			select {
			case <-stopCh:
				return
			case <-ticker.C:
				nowMs := t.nowFn()
				if nowMs-lastHeartbeatMs > suspendGapThresholdMs {
					t.HandleSuspendGap(lastHeartbeatMs, nowMs)
				}
				lastHeartbeatMs = nowMs
			}
		}
	}()
}

func (t *ActivityTracker) Current() *CurrentState {
	t.mu.Lock()
	defer t.mu.Unlock()

	isIdle := t.isIdleLocked()
	curApp := ""
	if t.hasFocus && !isIdle {
		curApp = t.appID
	}
	var media *MediaInfo
	if t.media != nil {
		copied := *t.media
		media = &copied
	}
	return &CurrentState{
		AgentID:      t.agentID,
		ObservedAtMs: t.nowFn(),
		AppID:        curApp,
		Title:        t.title,
		Workspace:    t.workspace,
		IsIdle:       isIdle,
		Media:        media,
	}
}

func escapePromLabel(val string) string {
	val = strings.ReplaceAll(val, "\\", "\\\\")
	val = strings.ReplaceAll(val, "\"", "\\\"")
	val = strings.ReplaceAll(val, "\n", "\\n")
	return val
}

func (t *ActivityTracker) MetricsText() string {
	t.mu.Lock()
	nowMs := t.nowFn()
	t.updateTimeLocked(nowMs)

	agentID := t.agentID
	isIdle := t.isIdleLocked()
	state := "idle"
	if !isIdle && t.hasFocus && t.appID != "" {
		state = t.appID
	}
	var media *MediaInfo
	if t.media != nil && t.media.Playing && t.media.PlayerName != "" {
		copied := *t.media
		media = &copied
	}

	apps := make([]string, 0, len(t.appFocusMs))
	for app := range t.appFocusMs {
		apps = append(apps, app)
	}
	sort.Strings(apps)

	type totalsPair struct {
		app      string
		focusMs  int64
		activeMs int64
	}
	totals := make([]totalsPair, 0, len(apps))
	for _, app := range apps {
		totals = append(totals, totalsPair{
			app:      app,
			focusMs:  t.appFocusMs[app],
			activeMs: t.appActiveMs[app],
		})
	}
	t.mu.Unlock()

	var buf bytes.Buffer
	escAgent := escapePromLabel(agentID)

	buf.WriteString("# HELP aqua_online Current activity state (application name or idle)\n")
	buf.WriteString("# TYPE aqua_online gauge\n")
	fmt.Fprintf(&buf, "aqua_online{agent_id=\"%s\",state=\"%s\"} 1\n", escAgent, escapePromLabel(state))

	if media != nil {
		buf.WriteString("# HELP aqua_media_playing Currently playing media\n")
		buf.WriteString("# TYPE aqua_media_playing gauge\n")
		fmt.Fprintf(&buf, "aqua_media_playing{agent_id=\"%s\",player=\"%s\",title=\"%s\",artist=\"%s\"} 1\n",
			escAgent,
			escapePromLabel(media.PlayerName),
			escapePromLabel(media.Title),
			escapePromLabel(media.Artist),
		)
	}

	if len(totals) > 0 {
		buf.WriteString("# HELP aqua_app_active_seconds_total Total active duration per application in seconds\n")
		buf.WriteString("# TYPE aqua_app_active_seconds_total counter\n")
		buf.WriteString("# HELP aqua_app_focus_seconds_total Total focus duration per application in seconds\n")
		buf.WriteString("# TYPE aqua_app_focus_seconds_total counter\n")

		for _, item := range totals {
			escApp := escapePromLabel(item.app)
			fmt.Fprintf(&buf, "aqua_app_active_seconds_total{agent_id=\"%s\",app_id=\"%s\"} %.3f\n",
				escAgent, escApp, float64(item.activeMs)/1000.0)
			fmt.Fprintf(&buf, "aqua_app_focus_seconds_total{agent_id=\"%s\",app_id=\"%s\"} %.3f\n",
				escAgent, escApp, float64(item.focusMs)/1000.0)
		}

		buf.WriteString("# HELP aqua_active_ms Total active time per application in milliseconds\n")
		buf.WriteString("# TYPE aqua_active_ms gauge\n")
		buf.WriteString("# HELP aqua_focus_ms Total focus time per application in milliseconds\n")
		buf.WriteString("# TYPE aqua_focus_ms gauge\n")
		for _, item := range totals {
			escApp := escapePromLabel(item.app)
			fmt.Fprintf(&buf, "aqua_active_ms{agent_id=\"%s\",app_id=\"%s\"} %d\n",
				escAgent, escApp, item.activeMs)
			fmt.Fprintf(&buf, "aqua_focus_ms{agent_id=\"%s\",app_id=\"%s\"} %d\n",
				escAgent, escApp, item.focusMs)
		}
	}

	return buf.String()
}

func NewMetricsServer(addr string, tracker *ActivityTracker) *http.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]bool{"ok": true})
	})
	mux.HandleFunc("/current", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(tracker.Current())
	})
	mux.HandleFunc("/metrics", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4")
		_, _ = w.Write([]byte(tracker.MetricsText()))
	})

	return &http.Server{
		Addr:         addr,
		Handler:      mux,
		ReadTimeout:  10 * time.Second,
		WriteTimeout: 10 * time.Second,
	}
}

func runMetricsServer(addr string, tracker *ActivityTracker, stopCh <-chan struct{}) {
	for {
		srv := NewMetricsServer(addr, tracker)
		done := make(chan struct{})
		go func() {
			select {
			case <-stopCh:
				ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				defer cancel()
				_ = srv.Shutdown(ctx)
			case <-done:
			}
		}()

		log.Printf("[metrics] listening on http://%s", addr)
		err := srv.ListenAndServe()
		close(done)
		if err == nil || errors.Is(err, http.ErrServerClosed) {
			return
		}
		log.Printf("[metrics] listen %s failed: %v (retrying in 5s)", addr, err)
		select {
		case <-stopCh:
			return
		case <-time.After(5 * time.Second):
		}
	}
}
