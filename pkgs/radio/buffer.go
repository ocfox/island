package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/dhowden/tag"
)

type bufCall struct {
	done chan struct{}
	name string
	err  error
}

type cachedCover struct {
	data []byte
	mime string
}

var ffmpegDurRe = regexp.MustCompile(`Duration:\s*(\d+):(\d+):(\d+(?:\.\d+)?)`)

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
	shouldStart := p.current == nil && !p.loading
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
	if err == nil {
		_, _ = p.ensureStreamFile(ctx, t)
	}
	cancel()
	if err != nil {
		return
	}
	p.mu.Lock()
	keep := p.bufKeepSetLocked()
	p.mu.Unlock()
	p.pruneBufferLRU(keep)
}

func (p *Player) bufFileName(t Track) string {
	ext := strings.ToLower(filepath.Ext(t.FileName))
	if ext == "" {
		ext = extForMime(t.MimeType)
	}
	return fmt.Sprintf("track-%d%s", t.ID, ext)
}

func (p *Player) streamFileName(t Track) string {
	_, fmtName, _ := streamFormat(t)
	return fmt.Sprintf("track-%d.stream.%s", t.ID, fmtName)
}

// ensureStreamFile returns a cached lossless MSE-ready file (`track-<id>.stream.{webm,mp4}`),
// remuxing once atomically via `.part` + singleflight so `start=0` streams spawn zero ffmpeg processes.
func (p *Player) ensureStreamFile(ctx context.Context, t Track) (string, error) {
	streamName := p.streamFileName(t)
	streamAbs := filepath.Join(p.cfg.BufferDir, streamName)
	if fi, err := os.Stat(streamAbs); err == nil && fi.Size() > 0 {
		p.touchBuffer(streamName)
		return streamName, nil
	}

	srcName, err := p.ensureBuffered(ctx, t)
	if err != nil {
		return "", err
	}
	srcAbs := filepath.Join(p.cfg.BufferDir, srcName)

	p.bufMu.Lock()
	if call, ok := p.streamFlight[t.ID]; ok {
		p.bufMu.Unlock()
		select {
		case <-call.done:
			return call.name, call.err
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	call := &bufCall{done: make(chan struct{})}
	p.streamFlight[t.ID] = call
	p.bufMu.Unlock()

	defer func() {
		p.bufMu.Lock()
		delete(p.streamFlight, t.ID)
		p.bufMu.Unlock()
		close(call.done)
	}()

	if fi, err := os.Stat(streamAbs); err == nil && fi.Size() > 0 {
		p.touchBuffer(streamName)
		call.name = streamName
		return streamName, nil
	}

	_, ffmpegFmt, flags := streamFormat(t)
	partAbs := streamAbs + ".part"
	_ = os.Remove(partAbs)
	args := []string{"-hide_banner", "-loglevel", "error", "-y", "-i", srcAbs, "-vn", "-c:a", "copy", "-f", ffmpegFmt}
	args = append(args, flags...)
	args = append(args, partAbs)

	cmd := exec.CommandContext(ctx, "ffmpeg", args...)
	if err := cmd.Run(); err != nil {
		_ = os.Remove(partAbs)
		call.err = fmt.Errorf("ffmpeg remux failed: %w", err)
		return "", call.err
	}
	if err := os.Rename(partAbs, streamAbs); err != nil {
		_ = os.Remove(partAbs)
		call.err = err
		return "", err
	}
	p.touchBuffer(streamName)
	call.name = streamName
	return streamName, nil
}

func (p *Player) touchBuffer(name string) {
	p.bufMu.Lock()
	p.bufUsed[name] = time.Now()
	p.bufMu.Unlock()
}

func (p *Player) ensureBuffered(ctx context.Context, t Track) (string, error) {
	name := p.bufFileName(t)
	abs := filepath.Join(p.cfg.BufferDir, name)
	if fi, err := os.Stat(abs); err == nil && fi.Size() > 0 {
		p.touchBuffer(name)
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

func (p *Player) getCoverMem(id int64) (cachedCover, bool) {
	p.coverMu.Lock()
	defer p.coverMu.Unlock()
	c, ok := p.covers[id]
	return c, ok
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
		p.bufMu.Lock()
		used, ok := p.bufUsed[name]
		p.bufMu.Unlock()
		if !ok {
			used = fi.ModTime()
		}
		total += fi.Size()
		items = append(items, item{name: name, size: fi.Size(), modTime: used})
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
			p.bufMu.Lock()
			delete(p.bufUsed, it.name)
			p.bufMu.Unlock()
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
	for i := 0; i < len(p.requests) && i < 2; i++ {
		ids = append(ids, p.requests[i])
	}
	if len(p.history) > 0 {
		ids = append(ids, p.history[len(p.history)-1])
	}
	for _, id := range ids {
		if t, err := p.store.GetTrack(id); err == nil {
			keep[p.bufFileName(t)] = true
			keep[p.streamFileName(t)] = true
		}
	}
	return keep
}
