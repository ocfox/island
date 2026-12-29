package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
)

// kixConfig is resolved directly from the flake's kix configuration and target
// NixOS host config instead of hardcoding paths.
type kixConfig struct {
	Enabled     bool   `json:"hasKix"`
	HostName    string `json:"hostName"`
	SecretsDir  string `json:"secretsDir"`
	CacheDir    string `json:"cache"`
	HostKeyPath string `json:"hostKeyPath"`
}

func (c *kixConfig) pubPath(repo string) string {
	return filepath.Join(repo, filepath.FromSlash(strings.TrimPrefix(c.SecretsDir, "./")), "hosts", c.HostName+".pub")
}

func (c *kixConfig) hostCacheFiles(repo string) []string {
	base := filepath.Join(repo, filepath.FromSlash(strings.TrimPrefix(c.CacheDir, "./")), c.HostName)
	return []string{base + ".age", base + ".json"}
}

func loadKixConfig(repo, attrName string) (*kixConfig, error) {
	flakeCmd := exec.Command("nix", "eval", ".#kix", "--apply", `k: { secretsDir = k.secretsDir; cache = k.cache; }`, "--json")
	flakeCmd.Dir = repo
	flakeOut, err := flakeCmd.Output()
	if err != nil {
		return nil, fmt.Errorf("resolve flake kix config: %w", err)
	}
	var cfg kixConfig
	if err := json.Unmarshal(flakeOut, &cfg); err != nil {
		return nil, fmt.Errorf("parse flake kix config: %w", err)
	}

	hostExpr := fmt.Sprintf(".#nixosConfigurations.%s.config", attrName)
	hostApply := `c: { hasKix = c ? kix; hostName = c.networking.hostName; hostKeyPath = if (c ? kix) && (c.kix.hostKeys != []) then builtins.head c.kix.hostKeys else ""; }`
	hostCmd := exec.Command("nix", "eval", hostExpr, "--apply", hostApply, "--json")
	hostCmd.Dir = repo
	hostOut, err := hostCmd.Output()
	if err != nil {
		return nil, fmt.Errorf("resolve host kix config for %s: %w", attrName, err)
	}
	var hostCfg kixConfig
	if err := json.Unmarshal(hostOut, &hostCfg); err != nil {
		return nil, fmt.Errorf("parse host kix config for %s: %w", attrName, err)
	}

	cfg.Enabled = hostCfg.Enabled
	cfg.HostName = hostCfg.HostName
	cfg.HostKeyPath = hostCfg.HostKeyPath
	if cfg.HostName == "" {
		cfg.HostName = attrName
	}
	if cfg.Enabled && cfg.HostKeyPath == "" {
		return nil, fmt.Errorf("host %s enables kix but has empty kix.hostKeys", attrName)
	}
	if cfg.SecretsDir == "" || cfg.CacheDir == "" {
		return nil, fmt.Errorf("incomplete flake.kix config (secretsDir=%q, cache=%q)", cfg.SecretsDir, cfg.CacheDir)
	}
	return &cfg, nil
}

type kixPQKey struct {
	PublicKey  string
	PrivateKey []byte
}

func generateKixPQKey() (*kixPQKey, error) {
	privOut, err := exec.Command("age-keygen", "-pq").Output()
	if err != nil {
		return nil, fmt.Errorf("age-keygen -pq failed: %w", err)
	}
	pubCmd := exec.Command("age-keygen", "-y")
	pubCmd.Stdin = bytes.NewReader(privOut)
	pubOut, err := pubCmd.Output()
	if err != nil {
		return nil, fmt.Errorf("age-keygen -y failed: %w", err)
	}
	pubKey := strings.TrimSpace(string(pubOut))
	if !strings.HasPrefix(pubKey, "age1pq1") {
		return nil, fmt.Errorf("unexpected kix public key format (expected age1pq1...): %q", pubKey)
	}
	return &kixPQKey{
		PublicKey:  pubKey,
		PrivateKey: privOut,
	}, nil
}

type fileSnap struct {
	data []byte
	mode fs.FileMode
}

// kixTxn snapshots a host's pubkey and sealed cache files so any failure
// before inject-files cleanly rolls back repo mutations.
type kixTxn struct {
	mu         sync.Mutex
	repo       string
	pubPath    string
	pubExisted bool
	pubSnap    fileSnap
	cacheFiles map[string]*fileSnap // nil means the file did not exist
	committed  bool
	rolledBack bool
}

func beginKixTxn(repo string, cfg *kixConfig) (*kixTxn, error) {
	txn := &kixTxn{
		repo:       repo,
		pubPath:    cfg.pubPath(repo),
		cacheFiles: make(map[string]*fileSnap),
	}

	if info, err := os.Stat(txn.pubPath); err == nil {
		data, err := os.ReadFile(txn.pubPath)
		if err != nil {
			return nil, fmt.Errorf("snapshot %s: %w", txn.pubPath, err)
		}
		txn.pubExisted = true
		txn.pubSnap = fileSnap{data: data, mode: info.Mode().Perm()}
	} else if !os.IsNotExist(err) {
		return nil, fmt.Errorf("stat %s: %w", txn.pubPath, err)
	}

	for _, path := range cfg.hostCacheFiles(repo) {
		info, err := os.Stat(path)
		if err == nil {
			data, err := os.ReadFile(path)
			if err != nil {
				return nil, fmt.Errorf("snapshot %s: %w", path, err)
			}
			snap := fileSnap{data: data, mode: info.Mode().Perm()}
			txn.cacheFiles[path] = &snap
		} else if os.IsNotExist(err) {
			txn.cacheFiles[path] = nil
		} else {
			return nil, fmt.Errorf("stat %s: %w", path, err)
		}
	}

	return txn, nil
}

func (t *kixTxn) Commit() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.committed = true
}

// Rollback restores the snapshotted files if the transaction has not been
// committed. Returns (true, nil) when a rollback actually ran.
func (t *kixTxn) Rollback() (bool, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.committed || t.rolledBack {
		return false, nil
	}
	t.rolledBack = true
	var errs []string
	var resetPaths []string

	if t.pubExisted {
		if err := os.MkdirAll(filepath.Dir(t.pubPath), 0o755); err != nil {
			errs = append(errs, err.Error())
		} else if err := os.WriteFile(t.pubPath, t.pubSnap.data, t.pubSnap.mode); err != nil {
			errs = append(errs, err.Error())
		}
	} else {
		if err := os.Remove(t.pubPath); err != nil && !os.IsNotExist(err) {
			errs = append(errs, err.Error())
		}
		resetPaths = append(resetPaths, t.pubPath)
	}

	for path, snap := range t.cacheFiles {
		if snap != nil {
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				errs = append(errs, err.Error())
			} else if err := os.WriteFile(path, snap.data, snap.mode); err != nil {
				errs = append(errs, err.Error())
			}
		} else {
			if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
				errs = append(errs, err.Error())
			}
			resetPaths = append(resetPaths, path)
		}
	}

	if len(resetPaths) > 0 {
		args := append([]string{"-C", t.repo, "reset", "-q", "--"}, resetPaths...)
		_ = exec.Command("git", args...).Run()
	}

	if len(errs) > 0 {
		return true, fmt.Errorf("rollback kix state: %s", strings.Join(errs, "; "))
	}
	return true, nil
}

func relDisplay(repo, path string) string {
	if rel, err := filepath.Rel(repo, path); err == nil {
		return rel
	}
	return path
}
