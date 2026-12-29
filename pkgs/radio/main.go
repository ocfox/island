package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"log"
	"mime"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
)

//go:embed all:dist
var webFS embed.FS

type Config struct {
	Listen         string
	BaseURL        string
	DataDir        string
	BufferDir      string
	CacheMaxBytes  int64
	TGClientID     string
	TGClientSecret string
	SessionKey     string
	AllowedIDs     map[string]bool
	TGAPIID        int
	TGAPIHash      string
	TGBotToken     string
	TGChannelIDs   map[int64]bool
	SecureCookie   bool
}

func loadConfig() (Config, error) {
	env := func(k, def string) string {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			return v
		}
		return def
	}
	baseURL := strings.TrimRight(env("RADIO_BASE_URL", "https://radio.wren.asia"), "/")
	apiID, _ := strconv.Atoi(env("RADIO_TG_API_ID", "0"))
	cacheMaxGB, err := strconv.ParseInt(env("RADIO_CACHE_MAX_GB", "100"), 10, 64)
	if err != nil || cacheMaxGB <= 0 {
		cacheMaxGB = 100
	}

	allowed := map[string]bool{}
	for _, s := range strings.Split(env("RADIO_ALLOWED_IDS", ""), ",") {
		if s = strings.TrimSpace(s); s != "" {
			allowed[s] = true
		}
	}
	channels := map[int64]bool{}
	for _, s := range strings.Split(env("RADIO_TG_CHANNEL_IDS", ""), ",") {
		if s = strings.TrimSpace(s); s != "" {
			if id, err := strconv.ParseInt(s, 10, 64); err == nil {
				channels[id] = true
			}
		}
	}

	cfg := Config{
		Listen:         env("RADIO_LISTEN", "127.0.0.1:8090"),
		BaseURL:        baseURL,
		DataDir:        env("RADIO_DATA_DIR", "./data"),
		BufferDir:      env("RADIO_BUFFER_DIR", "./buffer"),
		CacheMaxBytes:  cacheMaxGB << 30,
		TGClientID:     env("RADIO_TG_CLIENT_ID", ""),
		TGClientSecret: env("RADIO_TG_CLIENT_SECRET", ""),
		SessionKey:     env("RADIO_SESSION_SECRET", "dev-insecure-key"),
		AllowedIDs:     allowed,
		TGAPIID:        apiID,
		TGAPIHash:      env("RADIO_TG_API_HASH", ""),
		TGBotToken:     env("RADIO_TG_BOT_TOKEN", ""),
		TGChannelIDs:   channels,
		SecureCookie:   strings.HasPrefix(baseURL, "https://"),
	}
	return cfg, nil
}

func setSecurityHeaders(w http.ResponseWriter) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Referrer-Policy", "no-referrer")
}

func main() {
	cfg, err := loadConfig()
	if err != nil {
		log.Fatalf("config error: %v", err)
	}
	if err := os.MkdirAll(cfg.DataDir, 0o750); err != nil {
		log.Fatalf("mkdir data dir: %v", err)
	}
	if err := os.MkdirAll(cfg.BufferDir, 0o750); err != nil {
		log.Fatalf("mkdir buffer dir: %v", err)
	}

	store, err := openStore(cfg.DataDir)
	if err != nil {
		log.Fatalf("open store: %v", err)
	}
	defer store.Close()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	auth := newAuth(cfg)
	player := newPlayer(ctx, cfg, store)
	tgClient := newTGClient(cfg, store, player)
	player.SetTG(tgClient)

	player.Start()
	go func() {
		if err := tgClient.Run(ctx); err != nil && ctx.Err() == nil {
			log.Printf("mtproto stopped with error: %v", err)
		}
	}()

	distFS, err := fs.Sub(webFS, "dist")
	if err != nil {
		log.Fatalf("embed dist: %v", err)
	}
	staticHandler := buildStaticHandler(distFS, func(r *http.Request) []byte {
		user, ok := auth.currentUser(r)
		if !ok {
			return []byte("null")
		}
		payload := struct {
			Me    User          `json:"me"`
			Radio RadioSnapshot `json:"radio"`
		}{
			Me:    user,
			Radio: player.Snapshot(),
		}
		raw, err := json.Marshal(payload)
		if err != nil {
			return []byte("null")
		}
		raw = bytes.ReplaceAll(raw, []byte("\u2028"), []byte(`\u2028`))
		raw = bytes.ReplaceAll(raw, []byte("\u2029"), []byte(`\u2029`))
		return raw
	})

	mux := http.NewServeMux()
	mux.HandleFunc("GET /auth/login", auth.handleLogin)
	mux.HandleFunc("GET /auth/callback", auth.handleCallback)
	mux.HandleFunc("GET /auth/verify", auth.handleVerify)

	mux.HandleFunc("GET /api/me", func(w http.ResponseWriter, r *http.Request) {
		user, ok := auth.currentUser(r)
		if !ok {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"user": user})
	})

	requireAuth := func(fn func(http.ResponseWriter, *http.Request, User)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			user, ok := auth.currentUser(r)
			if !ok {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			fn(w, r, user)
		}
	}

	mux.HandleFunc("GET /api/library", requireAuth(func(w http.ResponseWriter, r *http.Request, _ User) {
		player.handleLibrary(w, r)
	}))
	mux.HandleFunc("GET /api/messages", requireAuth(func(w http.ResponseWriter, r *http.Request, _ User) {
		player.handleMessages(w, r)
	}))
	mux.HandleFunc("GET /api/stream/{id}", requireAuth(func(w http.ResponseWriter, r *http.Request, _ User) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		player.handleStream(w, r, id)
	}))
	mux.HandleFunc("GET /api/cover/{id}", requireAuth(func(w http.ResponseWriter, r *http.Request, _ User) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		player.handleCover(w, r, id)
	}))
	mux.HandleFunc("GET /api/lyrics/{id}", requireAuth(func(w http.ResponseWriter, r *http.Request, _ User) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		player.handleLyrics(w, r, id)
	}))
	mux.HandleFunc("GET /ws", requireAuth(player.handleWS))
	mux.Handle("/", staticHandler)

	srv := &http.Server{
		Addr:              cfg.Listen,
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		log.Printf("radio listening on %s (%s)", cfg.Listen, cfg.BaseURL)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("http serve: %v", err)
		}
	}()

	<-ctx.Done()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = srv.Shutdown(shutdownCtx)
}

var assetRefRe = regexp.MustCompile(`(?:href|src)="(/assets/[^"]+\.(?:css|js))"`)

func buildEarlyHintsLink(indexHTML []byte) string {
	seen := map[string]struct{}{}
	var parts []string
	for _, m := range assetRefRe.FindAllSubmatch(indexHTML, -1) {
		urlPath := string(m[1])
		if _, dup := seen[urlPath]; dup {
			continue
		}
		seen[urlPath] = struct{}{}
		as := "script"
		if strings.HasSuffix(urlPath, ".css") {
			as = "style"
		}
		parts = append(parts, fmt.Sprintf("<%s>; rel=preload; as=%s; crossorigin", urlPath, as))
	}
	return strings.Join(parts, ", ")
}

func buildStaticHandler(dist fs.FS, bootFn func(*http.Request) []byte) http.Handler {
	type asset struct {
		data  []byte
		ctype string
		etag  string
	}
	assets := map[string]asset{}
	_ = fs.WalkDir(dist, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		data, err := fs.ReadFile(dist, path)
		if err != nil {
			return nil
		}
		sum := sha256.Sum256(data)
		etag := fmt.Sprintf(`"%s"`, hex.EncodeToString(sum[:8]))
		ctype := mime.TypeByExtension(filepath.Ext(path))
		if ctype == "" {
			ctype = http.DetectContentType(data)
		}
		assets["/"+path] = asset{data: data, ctype: ctype, etag: etag}
		return nil
	})
	var earlyHintsLink string
	var indexPrefix, indexSuffix []byte
	if idx, ok := assets["/index.html"]; ok {
		earlyHintsLink = buildEarlyHintsLink(idx.data)
		if pos := bytes.LastIndex(idx.data, []byte("</head>")); pos >= 0 {
			indexPrefix = idx.data[:pos]
			indexSuffix = idx.data[pos:]
		}
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		setSecurityHeaders(w)
		p := r.URL.Path
		if p == "/" {
			p = "/index.html"
		}
		a, ok := assets[p]
		if !ok {
			a, ok = assets["/index.html"]
			if !ok {
				http.NotFound(w, r)
				return
			}
			p = "/index.html"
		}
		if p == "/index.html" && bootFn != nil && len(indexPrefix) > 0 {
			if earlyHintsLink != "" {
				w.Header().Set("Link", earlyHintsLink)
			}
			w.Header().Set("Content-Type", a.ctype)
			w.Header().Set("Cache-Control", "private, no-store")
			boot := bootFn(r)
			_, _ = w.Write(indexPrefix)
			_, _ = w.Write([]byte("<script>window.__BOOT__="))
			_, _ = w.Write(boot)
			_, _ = w.Write([]byte(";</script>"))
			_, _ = w.Write(indexSuffix)
			return
		}
		if r.Header.Get("If-None-Match") == a.etag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("Content-Type", a.ctype)
		w.Header().Set("ETag", a.etag)
		if strings.HasPrefix(p, "/assets/") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "no-cache")
		}
		_, _ = w.Write(a.data)
	})
}
