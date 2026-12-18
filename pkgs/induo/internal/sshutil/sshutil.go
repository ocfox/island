// Package sshutil handles ephemeral Ed25519 host keys, strict fingerprint
// pinning for the RAM stage, and standard SSH client connections to source hosts.
package sshutil

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
	"golang.org/x/term"
)

// EphemeralHostKey holds a freshly generated Ed25519 SSH host key pair for a
// single RAM stage session, eliminating static /nix/store private keys and TOFU.
type EphemeralHostKey struct {
	Signer      ssh.Signer
	PrivatePEM  []byte
	Fingerprint string
}

// GenerateEphemeralHostKey creates a new Ed25519 host key in memory.
func GenerateEphemeralHostKey() (*EphemeralHostKey, error) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("generate ed25519 host key: %w", err)
	}
	block, err := ssh.MarshalPrivateKey(priv, "induo ephemeral stage key")
	if err != nil {
		return nil, fmt.Errorf("marshal private key: %w", err)
	}
	pemBytes := pem.EncodeToMemory(block)
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		return nil, fmt.Errorf("create signer: %w", err)
	}
	return &EphemeralHostKey{
		Signer:      signer,
		PrivatePEM:  pemBytes,
		Fingerprint: ssh.FingerprintSHA256(signer.PublicKey()),
	}, nil
}

// PinnedHostKeyCallback strictly accepts only the expected SHA-256 fingerprint.
func PinnedHostKeyCallback(expectedFingerprint string) ssh.HostKeyCallback {
	return func(_ string, _ net.Addr, key ssh.PublicKey) error {
		got := ssh.FingerprintSHA256(key)
		if got != expectedFingerprint {
			return fmt.Errorf("host key mismatch: got %s, expected %s", got, expectedFingerprint)
		}
		return nil
	}
}

// LoadAuthMethods gathers auth methods from SSH_AUTH_SOCK and default identity files.
func LoadAuthMethods() []ssh.AuthMethod {
	var methods []ssh.AuthMethod

	if sock := os.Getenv("SSH_AUTH_SOCK"); sock != "" {
		if conn, err := net.Dial("unix", sock); err == nil {
			methods = append(methods, ssh.PublicKeysCallback(agent.NewClient(conn).Signers))
		}
	}

	if home, err := os.UserHomeDir(); err == nil {
		var signers []ssh.Signer
		for _, name := range []string{"id_ed25519", "id_ecdsa", "id_rsa"} {
			path := filepath.Join(home, ".ssh", name)
			data, err := os.ReadFile(path)
			if err != nil {
				continue
			}
			signer, err := ssh.ParsePrivateKey(data)
			if err == nil {
				signers = append(signers, signer)
			}
		}
		if len(signers) > 0 {
			methods = append(methods, ssh.PublicKeys(signers...))
		}
	}

	return methods
}

// LoadLocalPublicKeys returns authorized_keys-formatted lines from ssh-agent and ~/.ssh/*.pub.
func LoadLocalPublicKeys() []string {
	var out []string
	seen := make(map[string]bool)
	add := func(line string) {
		if line != "" && !seen[line] {
			seen[line] = true
			out = append(out, line)
		}
	}

	if sock := os.Getenv("SSH_AUTH_SOCK"); sock != "" {
		if conn, err := net.Dial("unix", sock); err == nil {
			defer conn.Close()
			if keys, err := agent.NewClient(conn).List(); err == nil {
				for _, k := range keys {
					add(string(ssh.MarshalAuthorizedKey(k)))
				}
			}
		}
	}

	if home, err := os.UserHomeDir(); err == nil {
		for _, name := range []string{"id_ed25519.pub", "id_ecdsa.pub", "id_rsa.pub"} {
			data, err := os.ReadFile(filepath.Join(home, ".ssh", name))
			if err == nil {
				add(string(data))
			}
		}
	}

	return out
}

// Dial connects to an SSH endpoint with explicit host key callback and timeout.
func Dial(addr, user string, auth []ssh.AuthMethod, hostKeyCB ssh.HostKeyCallback, timeout time.Duration) (*ssh.Client, error) {
	if hostKeyCB == nil {
		hostKeyCB = ssh.InsecureIgnoreHostKey()
	}
	cfg := &ssh.ClientConfig{
		User:            user,
		Auth:            auth,
		HostKeyCallback: hostKeyCB,
		Timeout:         timeout,
	}
	return ssh.Dial("tcp", addr, cfg)
}

// PromptPassword prompts for a password without echoing to the terminal.
func PromptPassword(prompt string) (string, error) {
	fmt.Fprint(os.Stderr, prompt)
	pw, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return "", err
	}
	return string(pw), nil
}
