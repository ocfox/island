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

const (
	ipv6Freebind = 78
	pendingFile  = "/run/deployd-pending"
	rollbackUnit = "deployd-rollback"
	rollbackWait = "120s"
)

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

func reply(w http.ResponseWriter, code int, payload map[string]any) {
	payload["host"] = host
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(payload)
}

func runAll(cmds ...[]string) (string, error) {
	var buf bytes.Buffer
	for _, args := range cmds {
		cmd := exec.Command(args[0], args[1:]...)
		cmd.Stdout, cmd.Stderr = &buf, &buf
		if err := cmd.Run(); err != nil {
			return buf.String(), err
		}
	}
	return buf.String(), nil
}

func stopRollback() {
	_ = exec.Command("systemctl", "stop", rollbackUnit+".timer").Run()
	_ = exec.Command("systemctl", "reset-failed", rollbackUnit+".service", rollbackUnit+".timer").Run()
}

func handle(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		reply(w, http.StatusOK, map[string]any{"ok": true, "msg": "ready"})
		return
	}
	if r.Method != http.MethodPost {
		reply(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "msg": "method not allowed"})
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<16))
	if err != nil || !verify(body, r.Header.Get("X-Island-Signature")) {
		reply(w, http.StatusForbidden, map[string]any{"ok": false, "msg": "invalid signature"})
		return
	}
	var req struct {
		Target string `json:"target"`
		Action string `json:"action"`
	}
	if err := json.Unmarshal(body, &req); err != nil || !targetRe.MatchString(req.Target) {
		reply(w, http.StatusBadRequest, map[string]any{"ok": false, "msg": "invalid target"})
		return
	}
	if !mu.TryLock() {
		reply(w, http.StatusConflict, map[string]any{"ok": false, "msg": "deploy in progress"})
		return
	}
	defer mu.Unlock()

	if req.Action == "confirm" {
		pending, err := os.ReadFile(pendingFile)
		if err != nil || strings.TrimSpace(string(pending)) != req.Target {
			reply(w, http.StatusConflict, map[string]any{"ok": false, "msg": "no matching pending deploy"})
			return
		}
		stopRollback()
		out, err := runAll(
			[]string{"nix-env", "-p", "/nix/var/nix/profiles/system", "--set", req.Target},
			[]string{filepath.Join(req.Target, "bin/switch-to-configuration"), "boot"},
		)
		if err != nil {
			reply(w, http.StatusInternalServerError, map[string]any{"ok": false, "msg": out})
			return
		}
		_ = os.Remove(pendingFile)
		reply(w, http.StatusOK, map[string]any{"ok": true, "msg": "switched"})
		return
	}

	if detach {
		// On kumo (Caddy host), run detached with local test + rollback watchdog.
		script := `
			set -uo pipefail
			target="$1"
			nix-store --realise "$target" --option max-jobs 0 || exit 1
			current="$(readlink -f /nix/var/nix/profiles/system)"
			systemctl stop deployd-rollback.timer 2>/dev/null || true
			systemctl reset-failed deployd-rollback.service deployd-rollback.timer 2>/dev/null || true
			systemd-run --unit=deployd-rollback --on-active=` + rollbackWait + ` "$current/bin/switch-to-configuration" test || exit 1
			if ! "$target/bin/switch-to-configuration" test; then
				"$current/bin/switch-to-configuration" test || true
				systemctl stop deployd-rollback.timer 2>/dev/null || true
				exit 1
			fi
			systemctl stop deployd-rollback.timer 2>/dev/null || true
			systemctl reset-failed deployd-rollback.service deployd-rollback.timer 2>/dev/null || true
			nix-env -p /nix/var/nix/profiles/system --set "$target" && exec "$target/bin/switch-to-configuration" boot
		`
		out, err := runAll([]string{
			"systemd-run", "--unit=island-deploy-self", "--collect",
			"--setenv=PATH=" + os.Getenv("PATH"),
			"sh", "-c", script, "_", req.Target,
		})
		if err != nil {
			reply(w, http.StatusInternalServerError, map[string]any{"ok": false, "msg": out})
			return
		}
		reply(w, http.StatusAccepted, map[string]any{"ok": true, "msg": "scheduled"})
		return
	}

	current, err := filepath.EvalSymlinks("/nix/var/nix/profiles/system")
	if err != nil {
		reply(w, http.StatusInternalServerError, map[string]any{"ok": false, "msg": err.Error()})
		return
	}
	if out, err := runAll([]string{"nix-store", "--realise", req.Target, "--option", "max-jobs", "0"}); err != nil {
		reply(w, http.StatusInternalServerError, map[string]any{"ok": false, "msg": out})
		return
	}

	stopRollback()
	if out, err := runAll([]string{
		"systemd-run", "--unit=" + rollbackUnit, "--on-active=" + rollbackWait,
		filepath.Join(current, "bin/switch-to-configuration"), "test",
	}); err != nil {
		reply(w, http.StatusInternalServerError, map[string]any{"ok": false, "msg": out})
		return
	}
	if err := os.WriteFile(pendingFile, []byte(req.Target+"\n"), 0o600); err != nil {
		stopRollback()
		reply(w, http.StatusInternalServerError, map[string]any{"ok": false, "msg": err.Error()})
		return
	}
	if out, err := runAll([]string{filepath.Join(req.Target, "bin/switch-to-configuration"), "test"}); err != nil {
		_, _ = runAll([]string{filepath.Join(current, "bin/switch-to-configuration"), "test"})
		stopRollback()
		_ = os.Remove(pendingFile)
		reply(w, http.StatusInternalServerError, map[string]any{"ok": false, "msg": out})
		return
	}
	reply(w, http.StatusOK, map[string]any{"ok": true, "msg": "testing", "confirm": true})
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
