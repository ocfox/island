package main

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
)

const ipv6Freebind = 78

var (
	host     = mustEnv("DEPLOY_HOST")
	bindAddr = mustEnv("DEPLOY_BIND")
	detach   = os.Getenv("DEPLOY_DETACH") == "1"
	secret   = loadSecret()
	targetRe = regexp.MustCompile(`^/nix/store/[0-9a-z]{32}-nixos-system-` + regexp.QuoteMeta(host) + `-[A-Za-z0-9._+-]+$`)
	mu       sync.Mutex
)

func mustEnv(key string) string {
	v := os.Getenv(key)
	if v == "" {
		log.Fatalf("missing required env %s", key)
	}
	return v
}

func loadSecret() []byte {
	path := filepath.Join(mustEnv("CREDENTIALS_DIRECTORY"), "deploy-token")
	b, err := os.ReadFile(path)
	if err != nil {
		log.Fatalf("read secret: %v", err)
	}
	return bytes.TrimSpace(b)
}

func verify(body []byte, header string) bool {
	if !strings.HasPrefix(header, "sha256=") {
		return false
	}
	sig, err := hex.DecodeString(strings.TrimSpace(strings.TrimPrefix(header, "sha256=")))
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, secret)
	mac.Write(body)
	return hmac.Equal(mac.Sum(nil), sig)
}

func reply(w http.ResponseWriter, code int, ok bool, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": ok, "host": host, "msg": msg})
}

func handle(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		reply(w, http.StatusOK, true, "ready")
		return
	}
	if r.Method != http.MethodPost {
		reply(w, http.StatusMethodNotAllowed, false, "method not allowed")
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<16))
	if err != nil || !verify(body, r.Header.Get("X-Island-Signature")) {
		reply(w, http.StatusForbidden, false, "invalid signature")
		return
	}
	var req struct {
		Target string `json:"target"`
	}
	if err := json.Unmarshal(body, &req); err != nil || !targetRe.MatchString(req.Target) {
		reply(w, http.StatusBadRequest, false, "invalid target")
		return
	}
	if !mu.TryLock() {
		reply(w, http.StatusConflict, false, "deploy in progress")
		return
	}
	defer mu.Unlock()

	if detach {
		cmd := exec.Command(
			"systemd-run", "--unit=island-deploy-self", "--collect",
			"--setenv=PATH="+os.Getenv("PATH"),
			"sh", "-ec", `nix-store --realise "$1" --option max-jobs 0 && nix-env -p /nix/var/nix/profiles/system --set "$1" && exec "$1/bin/switch-to-configuration" switch`,
			"_", req.Target,
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			reply(w, http.StatusInternalServerError, false, string(out))
			return
		}
		reply(w, http.StatusAccepted, true, "scheduled")
		return
	}

	var buf bytes.Buffer
	for _, args := range [][]string{
		{"nix-store", "--realise", req.Target, "--option", "max-jobs", "0"},
		{"nix-env", "-p", "/nix/var/nix/profiles/system", "--set", req.Target},
		{filepath.Join(req.Target, "bin/switch-to-configuration"), "switch"},
	} {
		cmd := exec.Command(args[0], args[1:]...)
		cmd.Stdout, cmd.Stderr = &buf, &buf
		if err := cmd.Run(); err != nil {
			reply(w, http.StatusInternalServerError, false, buf.String())
			return
		}
	}
	reply(w, http.StatusOK, true, "switched")
}

func main() {
	lc := net.ListenConfig{
		Control: func(network, _ string, c syscall.RawConn) error {
			if strings.HasPrefix(network, "tcp6") {
				_ = c.Control(func(fd uintptr) {
					_ = syscall.SetsockoptInt(int(fd), syscall.IPPROTO_IPV6, ipv6Freebind, 1)
				})
			}
			return nil
		},
	}
	ln, err := lc.Listen(context.Background(), "tcp", bindAddr)
	if err != nil {
		log.Fatalf("listen %s: %v", bindAddr, err)
	}
	log.Printf("deployd (%s) listening on %s (detach=%v)", host, bindAddr, detach)
	log.Fatal(http.Serve(ln, http.HandlerFunc(handle)))
}
