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
	cacheFiles := cfg.hostCacheFiles(repo)

	if err := os.MkdirAll(filepath.Dir(pub), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pub, []byte("age1pq1new\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(cacheFiles[0]), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range cacheFiles {
		if err := os.WriteFile(f, []byte("cipher"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	addArgs := append([]string{"-C", repo, "add", "-N", pub}, cacheFiles...)
	_ = exec.Command("git", addArgs...).Run()

	if _, err := txn.Rollback(); err != nil {
		t.Fatal(err)
	}

	if _, err := os.Stat(pub); !os.IsNotExist(err) {
		t.Fatalf("expected %s to be removed after rollback, err=%v", pub, err)
	}
	for _, f := range cacheFiles {
		if _, err := os.Stat(f); !os.IsNotExist(err) {
			t.Fatalf("expected %s to be removed after rollback, err=%v", f, err)
		}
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
	cacheFiles := cfg.hostCacheFiles(repo)
	bundleFile := cacheFiles[0]
	indexFile := cacheFiles[1]

	if err := os.MkdirAll(filepath.Dir(pub), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pub, []byte("age1pq1old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(bundleFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bundleFile, []byte("old-bundle"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(indexFile, []byte("{\"version\":1}"), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = exec.Command("git", "-C", repo, "add", pub, bundleFile, indexFile).Run()

	txn, err := beginKixTxn(repo, cfg)
	if err != nil {
		t.Fatal(err)
	}

	// Simulate rotation + reseal.
	if err := os.WriteFile(pub, []byte("age1pq1rotated\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bundleFile, []byte("new-bundle"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(indexFile, []byte("{\"version\":1,\"new\":true}"), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := txn.Rollback(); err != nil {
		t.Fatal(err)
	}

	gotPub, err := os.ReadFile(pub)
	if err != nil || string(gotPub) != "age1pq1old\n" {
		t.Fatalf("expected restored pubkey, got %q (err=%v)", gotPub, err)
	}
	gotBundle, err := os.ReadFile(bundleFile)
	if err != nil || string(gotBundle) != "old-bundle" {
		t.Fatalf("expected restored bundle, got %q (err=%v)", gotBundle, err)
	}
	gotIndex, err := os.ReadFile(indexFile)
	if err != nil || string(gotIndex) != "{\"version\":1}" {
		t.Fatalf("expected restored index, got %q (err=%v)", gotIndex, err)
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
