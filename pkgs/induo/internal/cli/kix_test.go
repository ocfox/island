package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func initTestGitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	cmd := exec.Command("git", "-C", dir, "init", "-q")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init failed: %v (%s)", err, out)
	}
	return dir
}

func TestKixTxnRollbackNewHost(t *testing.T) {
	repo := initTestGitRepo(t)
	cfg := &kixConfig{
		Enabled:     true,
		HostName:    "newhost",
		SecretsDir:  "./secrets",
		CacheDir:    "./secrets/cache",
		HostKeyPath: "/var/lib/kix/host.key",
	}

	txn, err := beginKixTxn(repo, cfg)
	if err != nil {
		t.Fatal(err)
	}

	pub := cfg.pubPath(repo)
	cacheDir := cfg.hostCacheDir(repo)
	cacheFile := filepath.Join(cacheDir, "secret-aaaa")

	if err := os.MkdirAll(filepath.Dir(pub), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pub, []byte("age1pq1new\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cacheFile, []byte("cipher"), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = exec.Command("git", "-C", repo, "add", "-N", pub, cacheFile).Run()

	if _, err := txn.Rollback(); err != nil {
		t.Fatal(err)
	}

	if _, err := os.Stat(pub); !os.IsNotExist(err) {
		t.Fatalf("expected %s to be removed after rollback, err=%v", pub, err)
	}
	if _, err := os.Stat(cacheDir); !os.IsNotExist(err) {
		t.Fatalf("expected %s to be removed after rollback, err=%v", cacheDir, err)
	}
	statusOut, err := exec.Command("git", "-C", repo, "status", "--porcelain").Output()
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(statusOut)) != "" {
		t.Fatalf("expected clean git status after rollback, got:\n%s", statusOut)
	}
}

func TestKixTxnRollbackExistingHost(t *testing.T) {
	repo := initTestGitRepo(t)
	cfg := &kixConfig{
		Enabled:     true,
		HostName:    "oldhost",
		SecretsDir:  "./custom-secrets",
		CacheDir:    "./custom-cache",
		HostKeyPath: "/var/lib/kix/host.key",
	}

	pub := cfg.pubPath(repo)
	cacheDir := cfg.hostCacheDir(repo)
	oldEntry := filepath.Join(cacheDir, "concord-1111")
	newEntry := filepath.Join(cacheDir, "concord-2222")

	if err := os.MkdirAll(filepath.Dir(pub), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pub, []byte("age1pq1old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(oldEntry, []byte("old-cipher"), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = exec.Command("git", "-C", repo, "add", pub, oldEntry).Run()

	txn, err := beginKixTxn(repo, cfg)
	if err != nil {
		t.Fatal(err)
	}

	// Simulate rotation + reseal.
	if err := os.WriteFile(pub, []byte("age1pq1rotated\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(oldEntry); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(newEntry, []byte("new-cipher"), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = exec.Command("git", "-C", repo, "add", "-N", newEntry).Run()

	if _, err := txn.Rollback(); err != nil {
		t.Fatal(err)
	}

	gotPub, err := os.ReadFile(pub)
	if err != nil || string(gotPub) != "age1pq1old\n" {
		t.Fatalf("expected restored pubkey, got %q (err=%v)", gotPub, err)
	}
	gotOld, err := os.ReadFile(oldEntry)
	if err != nil || string(gotOld) != "old-cipher" {
		t.Fatalf("expected restored cache entry, got %q (err=%v)", gotOld, err)
	}
	if _, err := os.Stat(newEntry); !os.IsNotExist(err) {
		t.Fatalf("expected new cache entry removed, err=%v", err)
	}
}

func TestKixTxnCommitIsNoop(t *testing.T) {
	repo := initTestGitRepo(t)
	cfg := &kixConfig{
		Enabled:     true,
		HostName:    "committed",
		SecretsDir:  "./secrets",
		CacheDir:    "./secrets/cache",
		HostKeyPath: "/var/lib/kix/host.key",
	}

	txn, err := beginKixTxn(repo, cfg)
	if err != nil {
		t.Fatal(err)
	}

	pub := cfg.pubPath(repo)
	if err := os.MkdirAll(filepath.Dir(pub), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pub, []byte("age1pq1keep\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	txn.Commit()

	if _, err := txn.Rollback(); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(pub)
	if err != nil || string(got) != "age1pq1keep\n" {
		t.Fatalf("committed pubkey should remain intact, got %q (err=%v)", got, err)
	}
}
