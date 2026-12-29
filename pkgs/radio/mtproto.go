package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/gotd/td/session"
	"github.com/gotd/td/telegram"
	"github.com/gotd/td/telegram/downloader"
	"github.com/gotd/td/telegram/updates"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
)

type sqliteUpdateStorage struct {
	store *Store
	mu    sync.Mutex
}

func (s *sqliteUpdateStorage) stateKey(uid int64) string {
	return fmt.Sprintf("tg_upd_state:%d", uid)
}
func (s *sqliteUpdateStorage) chanPtsKey(uid, cid int64) string {
	return fmt.Sprintf("tg_chan_pts:%d:%d", uid, cid)
}
func (s *sqliteUpdateStorage) chanHashKey(uid, cid int64) string {
	return fmt.Sprintf("tg_chan_hash:%d:%d", uid, cid)
}

func (s *sqliteUpdateStorage) GetState(_ context.Context, uid int64) (updates.State, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var st updates.State
	if !s.store.GetJSON(s.stateKey(uid), &st) {
		return updates.State{}, false, nil
	}
	return st, true, nil
}

func (s *sqliteUpdateStorage) SetState(_ context.Context, uid int64, st updates.State) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.store.SetJSON(s.stateKey(uid), st)
}

func (s *sqliteUpdateStorage) mutateState(uid int64, fn func(*updates.State)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var st updates.State
	if !s.store.GetJSON(s.stateKey(uid), &st) {
		return errors.New("state not found")
	}
	fn(&st)
	return s.store.SetJSON(s.stateKey(uid), st)
}

func (s *sqliteUpdateStorage) SetPts(_ context.Context, uid int64, pts int) error {
	return s.mutateState(uid, func(st *updates.State) { st.Pts = pts })
}
func (s *sqliteUpdateStorage) SetQts(_ context.Context, uid int64, qts int) error {
	return s.mutateState(uid, func(st *updates.State) { st.Qts = qts })
}
func (s *sqliteUpdateStorage) SetDate(_ context.Context, uid int64, date int) error {
	return s.mutateState(uid, func(st *updates.State) { st.Date = date })
}
func (s *sqliteUpdateStorage) SetSeq(_ context.Context, uid int64, seq int) error {
	return s.mutateState(uid, func(st *updates.State) { st.Seq = seq })
}
func (s *sqliteUpdateStorage) SetDateSeq(_ context.Context, uid int64, date, seq int) error {
	return s.mutateState(uid, func(st *updates.State) { st.Date, st.Seq = date, seq })
}

func (s *sqliteUpdateStorage) GetChannelPts(_ context.Context, uid, cid int64) (int, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v := s.store.GetKV(s.chanPtsKey(uid, cid))
	if v == "" {
		return 0, false, nil
	}
	n, err := strconv.Atoi(v)
	return n, err == nil, err
}

func (s *sqliteUpdateStorage) SetChannelPts(_ context.Context, uid, cid int64, pts int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.store.SetKV(s.chanPtsKey(uid, cid), strconv.Itoa(pts))
}

func (s *sqliteUpdateStorage) ForEachChannels(ctx context.Context, uid int64, f func(context.Context, int64, int) error) error {
	prefix := fmt.Sprintf("tg_chan_pts:%d:", uid)
	s.mu.Lock()
	kvs := s.store.ListKVPrefix(prefix)
	s.mu.Unlock()
	for k, v := range kvs {
		cid, err1 := strconv.ParseInt(strings.TrimPrefix(k, prefix), 10, 64)
		pts, err2 := strconv.Atoi(v)
		if err1 != nil || err2 != nil {
			continue
		}
		if err := f(ctx, cid, pts); err != nil {
			return err
		}
	}
	return nil
}

func (s *sqliteUpdateStorage) SetChannelAccessHash(_ context.Context, uid, cid, hash int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.store.SetKV(s.chanHashKey(uid, cid), strconv.FormatInt(hash, 10))
}

func (s *sqliteUpdateStorage) GetChannelAccessHash(_ context.Context, uid, cid int64) (int64, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v := s.store.GetKV(s.chanHashKey(uid, cid))
	if v == "" {
		return 0, false, nil
	}
	n, err := strconv.ParseInt(v, 10, 64)
	return n, err == nil, err
}

type TGClient struct {
	cfg    Config
	store  *Store
	player *Player

	apiMu sync.RWMutex
	api   *tg.Client
}

func newTGClient(cfg Config, store *Store, player *Player) *TGClient {
	return &TGClient{
		cfg:    cfg,
		store:  store,
		player: player,
	}
}

func (c *TGClient) Enabled() bool {
	return c.cfg.TGAPIID > 0 && c.cfg.TGAPIHash != "" && c.cfg.TGBotToken != ""
}

func (c *TGClient) Run(ctx context.Context) error {
	if !c.Enabled() {
		log.Printf("mtproto disabled (set RADIO_TG_API_ID, RADIO_TG_API_HASH, RADIO_TG_BOT_TOKEN to enable)")
		<-ctx.Done()
		return nil
	}

	sessPath := filepath.Join(c.cfg.DataDir, "tg.session")
	dispatcher := tg.NewUpdateDispatcher()

	dispatcher.OnNewChannelMessage(func(ctx context.Context, e tg.Entities, update *tg.UpdateNewChannelMessage) error {
		msg, ok := update.Message.(*tg.Message)
		if !ok {
			return nil
		}
		peerChan, ok := msg.PeerID.(*tg.PeerChannel)
		if !ok {
			return nil
		}
		// Telegram channel IDs in Bot API use -100<id> format; accept either raw id or -100<id>.
		if len(c.cfg.TGChannelIDs) > 0 && !c.cfg.TGChannelIDs[peerChan.ChannelID] && !c.cfg.TGChannelIDs[toBotChannelID(peerChan.ChannelID)] {
			return nil
		}
		var accessHash int64
		if ch, ok := e.Channels[peerChan.ChannelID]; ok {
			accessHash = ch.AccessHash
		}
		go c.handleIncoming(ctx, "channel", peerChan.ChannelID, accessHash, msg)
		return nil
	})

	dispatcher.OnDeleteChannelMessages(func(_ context.Context, _ tg.Entities, update *tg.UpdateDeleteChannelMessages) error {
		log.Printf("mtproto delete event: chan=%d msgs=%v", update.ChannelID, update.Messages)
		if len(c.cfg.TGChannelIDs) > 0 && !c.cfg.TGChannelIDs[update.ChannelID] && !c.cfg.TGChannelIDs[toBotChannelID(update.ChannelID)] {
			return nil
		}
		for _, msgID := range update.Messages {
			c.handleDeleted(update.ChannelID, msgID)
		}
		return nil
	})

	dispatcher.OnNewMessage(func(ctx context.Context, e tg.Entities, update *tg.UpdateNewMessage) error {
		msg, ok := update.Message.(*tg.Message)
		if !ok {
			return nil
		}
		peerUser, ok := msg.PeerID.(*tg.PeerUser)
		if !ok {
			return nil
		}
		if !c.cfg.AllowedIDs[fmt.Sprintf("%d", peerUser.UserID)] {
			if strings.HasPrefix(strings.TrimSpace(msg.Message), "/id") {
				c.replyUser(ctx, peerUser.UserID, e, fmt.Sprintf("你的 Telegram ID: %d", peerUser.UserID))
			}
			return nil
		}
		if strings.HasPrefix(strings.TrimSpace(msg.Message), "/") {
			go c.handleCommand(ctx, peerUser.UserID, e, strings.TrimSpace(msg.Message))
			return nil
		}
		var accessHash int64
		if u, ok := e.Users[peerUser.UserID]; ok {
			accessHash = u.AccessHash
		}
		go c.handleIncoming(ctx, "user", peerUser.UserID, accessHash, msg)
		return nil
	})

	updStore := &sqliteUpdateStorage{store: c.store}
	gaps := updates.New(updates.Config{
		Handler:      dispatcher,
		Storage:      updStore,
		AccessHasher: updStore,
		OnChannelTooLong: func(channelID int64) {
			log.Printf("mtproto channel %d gap too long", channelID)
		},
	})

	client := telegram.NewClient(c.cfg.TGAPIID, c.cfg.TGAPIHash, telegram.Options{
		SessionStorage: &session.FileStorage{Path: sessPath},
		UpdateHandler:  gaps,
	})

	return client.Run(ctx, func(ctx context.Context) error {
		status, err := client.Auth().Status(ctx)
		if err != nil {
			return err
		}
		if !status.Authorized {
			if _, err := client.Auth().Bot(ctx, c.cfg.TGBotToken); err != nil {
				return fmt.Errorf("mtproto bot login failed: %w", err)
			}
		}
		self, err := client.Self(ctx)
		if err != nil {
			return err
		}
		c.apiMu.Lock()
		c.api = client.API()
		c.apiMu.Unlock()
		log.Printf("mtproto connected as @%s (id=%d) with persistent gap recovery", self.Username, self.ID)
		return gaps.Run(ctx, client.API(), self.ID, updates.AuthOptions{
			IsBot: true,
		})
	})
}

func (c *TGClient) getAPI() (*tg.Client, error) {
	c.apiMu.RLock()
	defer c.apiMu.RUnlock()
	if c.api == nil {
		return nil, errors.New("mtproto client not ready")
	}
	return c.api, nil
}

func (c *TGClient) handleIncoming(ctx context.Context, peerKind string, peerID, accessHash int64, msg *tg.Message) {
	media, ok := msg.Media.(*tg.MessageMediaDocument)
	if !ok {
		return
	}
	doc, ok := media.Document.(*tg.Document)
	if !ok {
		return
	}

	fileName, title, performer, duration, isAudio := parseDocAttrs(doc)
	ext := strings.ToLower(filepath.Ext(fileName))

	// Case 1: Lyrics (.lrc) document — attach to replied audio message or matching stem.
	if ext == ".lrc" || strings.EqualFold(doc.MimeType, "text/plain") && ext == ".lrc" {
		if doc.Size > 512*1024 {
			log.Printf("skipping oversized lyrics doc %q (%d bytes)", fileName, doc.Size)
			return
		}
		text, err := c.downloadBytes(ctx, doc)
		if err != nil {
			log.Printf("lyrics download failed for %q: %v", fileName, err)
			return
		}
		if !utf8.Valid(text) {
			log.Printf("skipping non-utf8 lyrics %q", fileName)
			return
		}
		lrc := string(text)
		var trackID int64
		if rep, ok := msg.ReplyTo.(*tg.MessageReplyHeader); ok && rep.ReplyToMsgID > 0 {
			trackID, err = c.store.AttachLyricsByMessage(peerID, rep.ReplyToMsgID, lrc, msg.ID)
		}
		if trackID == 0 {
			stem := strings.TrimSuffix(filepath.Base(fileName), filepath.Ext(fileName))
			trackID, err = c.store.AttachLyricsByStem(peerID, stem, lrc, msg.ID)
		}
		if err == nil && trackID > 0 {
			log.Printf("attached lyrics %q to track #%d", fileName, trackID)
			c.player.OnLyricsUpdated(trackID)
		}
		return
	}

	// Case 2: Audio track (up to 2 GB via MTProto!).
	if !isAudio {
		return
	}
	if strings.TrimSpace(title) == "" {
		base := strings.TrimSuffix(filepath.Base(fileName), filepath.Ext(fileName))
		if base == "" {
			base = fmt.Sprintf("Track %d", doc.ID)
		}
		title = base
	}
	if strings.TrimSpace(fileName) == "" {
		fileName = fmt.Sprintf("%d%s", doc.ID, extForMime(doc.MimeType))
	}

	track := Track{
		UniqueID:     fmt.Sprintf("doc:%d", doc.ID),
		TGChannelID:  peerID,
		TGAccessHash: accessHash,
		TGPeerKind:   peerKind,
		TGMessageID:  msg.ID,
		TGDocID:      doc.ID,
		TGDocHash:    doc.AccessHash,
		TGFileRef:    append([]byte(nil), doc.FileReference...),
		TGDcID:       doc.DCID,
		MimeType:     doc.MimeType,
		FileName:     fileName,
		SizeBytes:    doc.Size,
		Title:        strings.TrimSpace(title),
		Artist:       strings.TrimSpace(performer),
		Duration:     duration,
		CreatedAt:    int64(msg.Date),
	}
	id, inserted, err := c.store.UpsertTrack(track)
	if err != nil {
		log.Printf("save track failed: %v", err)
		return
	}
	log.Printf("indexed telegram track #%d (%s, %d bytes, inserted=%v)", id, track.Title, track.SizeBytes, inserted)
	c.player.OnTrackAdded(id, inserted)
}

func (c *TGClient) handleDeleted(channelID int64, msgID int) {
	if deleted, ok, err := c.store.DeleteTrackByMessage(channelID, msgID); err != nil {
		log.Printf("delete track failed (chan=%d msg=%d): %v", channelID, msgID, err)
	} else if ok {
		log.Printf("deleted telegram track #%d (%s, msg=%d)", deleted.ID, deleted.Title, msgID)
		c.player.OnTrackDeleted(deleted)
	}
	if trackID, err := c.store.ClearLyricsByMessage(channelID, msgID); err != nil {
		log.Printf("clear lyrics failed (chan=%d msg=%d): %v", channelID, msgID, err)
	} else if trackID > 0 {
		log.Printf("cleared lyrics on track #%d (msg=%d)", trackID, msgID)
		c.player.OnLyricsUpdated(trackID)
	}
}

func (c *TGClient) handleCommand(ctx context.Context, userID int64, e tg.Entities, text string) {
	cmd := strings.Fields(text)[0]
	switch cmd {
	case "/id":
		c.replyUser(ctx, userID, e, fmt.Sprintf("你的 Telegram ID: %d", userID))
	case "/now":
		snap := c.player.Snapshot()
		if snap.Track == nil {
			c.replyUser(ctx, userID, e, "当前没有正在播放的曲目")
			return
		}
		c.replyUser(ctx, userID, e, fmt.Sprintf("正在播放：%s — %s", snap.Track.Title, snap.Track.Artist))
	case "/skip", "/next":
		go c.player.Next()
		c.replyUser(ctx, userID, e, "已切歌")
	case "/pause":
		go c.player.SetPaused(true)
		c.replyUser(ctx, userID, e, "已暂停")
	case "/play", "/resume":
		go c.player.SetPaused(false)
		c.replyUser(ctx, userID, e, "已继续播放")
	case "/stats":
		c.replyUser(ctx, userID, e, fmt.Sprintf("曲库：%d 首", c.store.TrackCount()))
	case "/sync":
		c.replyUser(ctx, userID, e, "开始对账频道已删除消息…")
		deleted, checked, err := c.ReconcileDeletedTracks(ctx)
		if err != nil {
			c.replyUser(ctx, userID, e, fmt.Sprintf("对账失败：%v", err))
			return
		}
		c.replyUser(ctx, userID, e, fmt.Sprintf("对账完成：检查 %d 首，清理已删除 %d 首（剩余 %d 首）", checked, deleted, c.store.TrackCount()))
	}
}

// ReconcileDeletedTracks checks indexed channel messages in batches of 100 via channels.GetMessages
// and removes any track whose Telegram message now returns MessageEmpty.
func (c *TGClient) ReconcileDeletedTracks(ctx context.Context) (deleted int, checked int, err error) {
	api, err := c.getAPI()
	if err != nil {
		return 0, 0, err
	}
	tracks, err := c.store.ListTracks()
	if err != nil {
		return 0, 0, err
	}
	type chanKey struct {
		id   int64
		hash int64
	}
	groups := map[chanKey][]Track{}
	for _, t := range tracks {
		if t.TGPeerKind != "channel" || t.TGChannelID == 0 || t.TGMessageID <= 0 {
			continue
		}
		key := chanKey{id: t.TGChannelID, hash: t.TGAccessHash}
		groups[key] = append(groups[key], t)
	}
	const batchSize = 100
	for key, list := range groups {
		for i := 0; i < len(list); i += batchSize {
			end := i + batchSize
			if end > len(list) {
				end = len(list)
			}
			chunk := list[i:end]
			ids := make([]tg.InputMessageClass, len(chunk))
			for j, t := range chunk {
				ids[j] = &tg.InputMessageID{ID: t.TGMessageID}
			}
			res, gErr := api.ChannelsGetMessages(ctx, &tg.ChannelsGetMessagesRequest{
				Channel: &tg.InputChannel{ChannelID: key.id, AccessHash: key.hash},
				ID:      ids,
			})
			if gErr != nil {
				return deleted, checked, fmt.Errorf("channel %d batch %d: %w", key.id, i, gErr)
			}
			mc, ok := res.(*tg.MessagesChannelMessages)
			if !ok {
				continue
			}
			checked += len(chunk)
			byMsg := make(map[int]tg.MessageClass, len(mc.Messages))
			for _, m := range mc.Messages {
				byMsg[m.GetID()] = m
			}
			for _, t := range chunk {
				m, exists := byMsg[t.TGMessageID]
				_, isEmpty := m.(*tg.MessageEmpty)
				if !exists || isEmpty {
					if del, ok, dErr := c.store.DeleteTrackByMessage(key.id, t.TGMessageID); dErr == nil && ok {
						log.Printf("sync deleted track #%d (%s, msg=%d)", del.ID, del.Title, t.TGMessageID)
						c.player.OnTrackDeleted(del)
						deleted++
					}
				}
			}
		}
	}
	return deleted, checked, nil
}

func (c *TGClient) replyUser(ctx context.Context, userID int64, e tg.Entities, text string) {
	api, err := c.getAPI()
	if err != nil {
		return
	}
	u, ok := e.Users[userID]
	if !ok {
		return
	}
	_, _ = api.MessagesSendMessage(ctx, &tg.MessagesSendMessageRequest{
		Peer:     &tg.InputPeerUser{UserID: u.ID, AccessHash: u.AccessHash},
		Message:  text,
		RandomID: time.Now().UnixNano(),
	})
}

func (c *TGClient) downloadBytes(ctx context.Context, doc *tg.Document) ([]byte, error) {
	api, err := c.getAPI()
	if err != nil {
		return nil, err
	}
	loc := &tg.InputDocumentFileLocation{
		ID:            doc.ID,
		AccessHash:    doc.AccessHash,
		FileReference: doc.FileReference,
	}
	var buf bytes.Buffer
	d := downloader.NewDownloader()
	if _, err := d.Download(api, loc).WithThreads(1).Stream(ctx, &buf); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// DownloadTrack downloads a Telegram document of any size (up to 2 GB) to destPath atomically.
// Transparently refreshes expired file references via channels.GetMessages.
func (c *TGClient) DownloadTrack(ctx context.Context, track Track, destPath string) error {
	err := c.downloadToPath(ctx, track, destPath)
	if err == nil {
		return nil
	}
	if !tgerr.Is(err, "FILE_REFERENCE_EXPIRED") && !strings.Contains(err.Error(), "FILE_REFERENCE") {
		return err
	}
	refreshed, rErr := c.refreshFileRef(ctx, track)
	if rErr != nil {
		return fmt.Errorf("file ref expired and refresh failed: %w", rErr)
	}
	track.TGFileRef = refreshed
	_ = c.store.UpdateFileRef(track.ID, refreshed)
	return c.downloadToPath(ctx, track, destPath)
}

func (c *TGClient) downloadToPath(ctx context.Context, track Track, destPath string) error {
	api, err := c.getAPI()
	if err != nil {
		return err
	}
	tmpPath := destPath + ".part"
	_ = os.Remove(tmpPath)

	loc := &tg.InputDocumentFileLocation{
		ID:            track.TGDocID,
		AccessHash:    track.TGDocHash,
		FileReference: track.TGFileRef,
	}
	d := downloader.NewDownloader().WithPartSize(512 * 1024)
	if _, err := d.Download(api, loc).WithThreads(2).ToPath(ctx, tmpPath); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Chmod(tmpPath, 0o640); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return os.Rename(tmpPath, destPath)
}

func (c *TGClient) refreshFileRef(ctx context.Context, track Track) ([]byte, error) {
	api, err := c.getAPI()
	if err != nil {
		return nil, err
	}
	if track.TGPeerKind != "channel" {
		res, err := api.MessagesGetMessages(ctx, []tg.InputMessageClass{&tg.InputMessageID{ID: track.TGMessageID}})
		if err != nil {
			return nil, err
		}
		return extractRefFromMessages(res, track.TGDocID)
	}
	res, err := api.ChannelsGetMessages(ctx, &tg.ChannelsGetMessagesRequest{
		Channel: &tg.InputChannel{ChannelID: track.TGChannelID, AccessHash: track.TGAccessHash},
		ID:      []tg.InputMessageClass{&tg.InputMessageID{ID: track.TGMessageID}},
	})
	if err != nil {
		return nil, err
	}
	return extractRefFromMessages(res, track.TGDocID)
}

func extractRefFromMessages(res tg.MessagesMessagesClass, docID int64) ([]byte, error) {
	var msgs []tg.MessageClass
	switch m := res.(type) {
	case *tg.MessagesChannelMessages:
		msgs = m.Messages
	case *tg.MessagesMessages:
		msgs = m.Messages
	case *tg.MessagesMessagesSlice:
		msgs = m.Messages
	}
	for _, mc := range msgs {
		msg, ok := mc.(*tg.Message)
		if !ok {
			continue
		}
		media, ok := msg.Media.(*tg.MessageMediaDocument)
		if !ok {
			continue
		}
		doc, ok := media.Document.(*tg.Document)
		if !ok || doc.ID != docID {
			continue
		}
		return append([]byte(nil), doc.FileReference...), nil
	}
	return nil, errors.New("document not found in refreshed message")
}

func parseDocAttrs(doc *tg.Document) (fileName, title, performer string, duration float64, isAudio bool) {
	if strings.HasPrefix(strings.ToLower(doc.MimeType), "audio/") {
		isAudio = true
	}
	for _, attr := range doc.Attributes {
		switch a := attr.(type) {
		case *tg.DocumentAttributeFilename:
			fileName = a.FileName
		case *tg.DocumentAttributeAudio:
			if !a.Voice {
				isAudio = true
			}
			title = a.Title
			performer = a.Performer
			duration = float64(a.Duration)
		}
	}
	if !isAudio {
		switch strings.ToLower(filepath.Ext(fileName)) {
		case ".opus", ".ogg", ".oga", ".mp3", ".m4a", ".aac", ".flac", ".wav", ".ape", ".wma":
			isAudio = true
		}
	}
	return
}

func extForMime(mime string) string {
	switch strings.ToLower(strings.TrimSpace(mime)) {
	case "audio/ogg", "audio/opus":
		return ".opus"
	case "audio/mpeg", "audio/mp3":
		return ".mp3"
	case "audio/mp4", "audio/x-m4a", "audio/aac":
		return ".m4a"
	case "audio/flac", "audio/x-flac":
		return ".flac"
	case "audio/wav", "audio/x-wav":
		return ".wav"
	default:
		return ".bin"
	}
}

func toBotChannelID(rawID int64) int64 {
	return -(1000000000000 + rawID)
}
