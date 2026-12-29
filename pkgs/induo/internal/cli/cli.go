// Package cli implements the induo subcommands: probe, init, stage, and deploy.
package cli

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/klauspost/compress/zstd"
	"github.com/ocfox/induo/internal/boot"
	"github.com/ocfox/induo/internal/cpio"
	"github.com/ocfox/induo/internal/gen"
	"github.com/ocfox/induo/internal/probe"
	"github.com/ocfox/induo/internal/protocol"
	"github.com/ocfox/induo/internal/sshutil"
	"golang.org/x/crypto/ssh"
)

// Build-time defaults injected via -ldflags in package.nix.
var (
	DefaultStageDir     = ""
	DefaultStateVersion = ""
)

const remoteDir = "/var/tmp/induo"

// Run executes the CLI with the given arguments (excluding argv[0]).
func Run(args []string) error {
	if len(args) == 0 {
		printUsage()
		return nil
	}

	switch args[0] {
	case "probe":
		return cmdProbe(args[1:])
	case "init", "gen":
		return cmdInit(args[1:])
	case "stage":
		return cmdStage(args[1:])
	case "deploy", "write":
		return cmdDeploy(args[1:])
	case "-h", "--help", "help":
		printUsage()
		return nil
	default:
		printUsage()
		return fmt.Errorf("unknown command %q", args[0])
	}
}

func printUsage() {
	fmt.Fprintln(os.Stderr, `induo - modern kexec-free NixOS remote provisioner

Usage:
  induo probe  [flags] <target>   Read-only hardware, network, and bootloader probe
  induo init   [flags] <target>   Generate NixOS host + disko modules for island
  induo stage  [flags] <target>   Boot into ephemeral RAM stage and keep SSH open
  induo deploy [flags] <target>   Probe, plan, build, stage, stream-write, and reboot

Aliases: gen -> init, write -> deploy`)
}

type targetSpec struct {
	Raw           string
	User          string
	Host          string
	Port          int
	IdentityFiles []string
}

func parseTarget(raw string, port int, portSet bool) targetSpec {
	explicitUser := ""
	host := raw
	if u, h, ok := strings.Cut(raw, "@"); ok {
		explicitUser = u
		host = h
	}
	host = strings.Trim(host, "[]")

	spec := targetSpec{
		Raw:  raw,
		User: "root",
		Host: host,
		Port: port,
	}
	if explicitUser != "" {
		spec.User = explicitUser
	}

	// Resolve ~/.ssh/config via `ssh -G` so aliases, HostName, User, Port, and
	// IdentityFile behave identically to OpenSSH.
	if out, err := exec.Command("ssh", "-G", host).Output(); err == nil {
		for _, line := range strings.Split(string(out), "\n") {
			k, v, ok := strings.Cut(line, " ")
			if !ok {
				continue
			}
			v = strings.TrimSpace(v)
			switch k {
			case "hostname":
				if v != "" {
					spec.Host = strings.Trim(v, "[]")
				}
			case "user":
				if explicitUser == "" && v != "" {
					spec.User = v
				}
			case "port":
				if !portSet {
					if p, err := strconv.Atoi(v); err == nil && p > 0 {
						spec.Port = p
					}
				}
			case "identityfile":
				if strings.HasPrefix(v, "~/") {
					if home, err := os.UserHomeDir(); err == nil {
						v = filepath.Join(home, v[2:])
					}
				}
				if v != "" {
					spec.IdentityFiles = append(spec.IdentityFiles, v)
				}
			}
		}
	}
	return spec
}

func (t targetSpec) addr() string {
	return net.JoinHostPort(t.Host, strconv.Itoa(t.Port))
}

func connectSource(t targetSpec) (*ssh.Client, string, error) {
	auth := sshutil.LoadAuthMethods()
	client, err := sshutil.Dial(t.addr(), t.User, auth, nil, 15*time.Second)
	if err == nil {
		return client, "", nil
	}
	// Fall back to interactive password auth if key auth fails.
	pw, pwErr := sshutil.PromptPassword(fmt.Sprintf("induo: SSH password for %s: ", t.Raw))
	if pwErr != nil {
		return nil, "", err
	}
	auth = append(auth, ssh.Password(pw))
	client, err = sshutil.Dial(t.addr(), t.User, auth, nil, 15*time.Second)
	if err != nil {
		return nil, "", fmt.Errorf("ssh %s: %w", t.addr(), err)
	}
	return client, pw, nil
}

func runRemote(client *ssh.Client, sudo bool, sudoPW, script string) (string, error) {
	sess, err := client.NewSession()
	if err != nil {
		return "", err
	}
	defer sess.Close()

	var stdout, stderr bytes.Buffer
	sess.Stdout = &stdout
	sess.Stderr = &stderr

	cmd := "sh -c " + shellQuote(script)
	if sudo && client.User() != "root" {
		if sudoPW != "" {
			cmd = "sudo -S -p '' -- sh -c " + shellQuote(script)
			sess.Stdin = strings.NewReader(sudoPW + "\n")
		} else {
			cmd = "sudo -n -- sh -c " + shellQuote(script)
		}
	}
	if err := sess.Run(cmd); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
		}
		if msg == "" {
			msg = err.Error()
		}
		return stdout.String(), fmt.Errorf("remote command failed: %s", msg)
	}
	return stdout.String(), nil
}

func uploadFile(client *ssh.Client, remotePath string, r io.Reader, size int64, label string) error {
	sess, err := client.NewSession()
	if err != nil {
		return err
	}
	defer sess.Close()

	stdin, err := sess.StdinPipe()
	if err != nil {
		return err
	}
	var stderr bytes.Buffer
	sess.Stderr = &stderr

	if err := sess.Start("cat > " + shellQuote(remotePath)); err != nil {
		return err
	}

	pw := newProgressWriter(stdin, size, label)
	_, copyErr := io.CopyBuffer(pw, r, make([]byte, 1024*1024))
	pw.Finish()
	_ = stdin.Close()
	waitErr := sess.Wait()

	if copyErr != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return fmt.Errorf("upload %s: %w (%s)", remotePath, copyErr, msg)
		}
		return fmt.Errorf("upload %s: %w", remotePath, copyErr)
	}
	if waitErr != nil {
		return fmt.Errorf("upload %s: %s", remotePath, strings.TrimSpace(stderr.String()))
	}
	return nil
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
}

func printProbe(p *probe.Info, strat boot.Strategy, stratErr error) {
	fmt.Printf("  firmware    : %s\n", p.Firmware)
	fmt.Printf("  arch        : %s\n", p.Arch)
	fmt.Printf("  memory      : %d MiB\n", p.MemTotalKiB/1024)
	if p.V4 != nil {
		mode := "static"
		if p.V4.Dynamic {
			mode = "dhcp"
		}
		fmt.Printf("  IPv4        : %s via %s on %s (%s)\n", p.V4.Address, p.V4.Gateway, p.V4.Dev, mode)
	}
	if p.V6 != nil {
		mode := "static"
		if p.V6.Dynamic {
			mode = "dhcp"
		}
		fmt.Printf("  IPv6        : %s via %s on %s (%s)\n", p.V6.Address, p.V6.Gateway, p.V6.Dev, mode)
	}
	for _, d := range p.Disks {
		mark := ""
		if d.IsRoot {
			mark = " <- root"
		}
		model := ""
		if d.Model != "" {
			model = " (" + d.Model + ")"
		}
		fmt.Printf("  disk        : %s %.1f GiB%s%s\n", d.Path, float64(d.SizeBytes)/(1<<30), model, mark)
	}
	if stratErr == nil {
		fmt.Printf("  bootloader  : %s (%s)\n", strat.Name, strat.Summary)
	} else {
		fmt.Printf("  bootloader  : unavailable (%v)\n", stratErr)
	}
}

func findRepo() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "flake.nix")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("could not find flake.nix in current directory or any parent")
		}
		dir = parent
	}
}

func stageDir() (string, error) {
	if env := os.Getenv("INDUO_STAGE"); env != "" {
		return env, nil
	}
	if DefaultStageDir != "" {
		return DefaultStageDir, nil
	}
	return "", fmt.Errorf("INDUO_STAGE not set and binary has no embedded stage path")
}

func resolveStateVersion(repo string) (string, error) {
	if env := os.Getenv("INDUO_STATE_VERSION"); env != "" {
		return env, nil
	}
	if DefaultStateVersion != "" {
		return DefaultStateVersion, nil
	}
	cmd := exec.Command("nix", "eval", ".#inputs.nixpkgs.lib.trivial.release", "--raw")
	cmd.Dir = repo
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("resolve stateVersion: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}

func hostAttrName(explicit, host string) (string, error) {
	name := explicit
	if name == "" {
		name = strings.Split(host, ".")[0]
		name = strings.NewReplacer("-", "_", ":", "_").Replace(name)
	}
	if name == "" {
		return "", fmt.Errorf("empty host name; pass --name")
	}
	return name, nil
}

func loadKeys(repo, name string, explicit []string) ([]string, error) {
	seen := make(map[string]bool)
	var out []string
	add := func(k string) {
		k = strings.TrimSpace(k)
		if k != "" && !seen[k] {
			seen[k] = true
			out = append(out, k)
		}
	}

	if len(explicit) > 0 {
		for _, k := range explicit {
			k = strings.TrimSpace(k)
			if strings.HasPrefix(k, "ssh-") || strings.HasPrefix(k, "ecdsa-") || strings.HasPrefix(k, "sk-") {
				add(k)
				continue
			}
			data, err := os.ReadFile(k)
			if err != nil {
				return nil, fmt.Errorf("read key %s: %w", k, err)
			}
			add(string(data))
		}
		return out, nil
	}

	// Always include the operator's local public keys so the machine running induo
	// can authenticate into the RAM stage even if target host config uses keyFiles.
	for _, k := range sshutil.LoadLocalPublicKeys() {
		add(k)
	}

	if repo != "" && name != "" {
		expr := fmt.Sprintf(".#nixosConfigurations.%s.config", name)
		apply := `c: builtins.concatLists (builtins.map (u: u.openssh.authorizedKeys.keys ++ builtins.map builtins.readFile u.openssh.authorizedKeys.keyFiles) (builtins.attrValues c.users.users))`
		cmd := exec.Command("nix", "eval", expr, "--apply", apply, "--json")
		cmd.Dir = repo
		if raw, err := cmd.Output(); err == nil {
			var keys []string
			if json.Unmarshal(raw, &keys) == nil {
				for _, k := range keys {
					add(k)
				}
			}
		}
	}

	if len(out) > 0 {
		return out, nil
	}
	return nil, fmt.Errorf("no authorized SSH keys found; pass --key or add keys to your host config")
}

func buildStageOverlay(keys []string, p *probe.Info, hostKey *sshutil.EphemeralHostKey, baseStage string) ([]byte, error) {
	baseInitrd, err := os.ReadFile(filepath.Join(baseStage, "initrd"))
	if err != nil {
		return nil, fmt.Errorf("read stage initrd: %w", err)
	}

	netJSON, err := json.MarshalIndent(p.NetConfig(), "", "  ")
	if err != nil {
		return nil, err
	}

	entries := []cpio.Entry{
		{Name: "etc/induo", Mode: 0o040755},
		{Name: "etc/induo/host_ed25519", Mode: 0o100600, Body: hostKey.PrivatePEM},
		{Name: "etc/induo/net.json", Mode: 0o100644, Body: netJSON},
		{Name: "root", Mode: 0o040700},
		{Name: "root/.ssh", Mode: 0o040700},
		{Name: "root/.ssh/authorized_keys", Mode: 0o100600, Body: []byte(strings.Join(keys, "\n") + "\n")},
	}

	combined, err := cpio.AppendOverlay(baseInitrd, entries)
	if err != nil {
		return nil, err
	}

	var compressed bytes.Buffer
	zw, err := zstd.NewWriter(&compressed, zstd.WithEncoderLevel(zstd.SpeedDefault))
	if err != nil {
		return nil, err
	}
	if _, err := zw.Write(combined); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return compressed.Bytes(), nil
}

func checkSpace(p *probe.Info, strat boot.Strategy, stageBytes, grubBytes int64) error {
	stageKiB := stageBytes/1024 + 10240
	if free, ok := p.FreeKiB["/var/tmp"]; ok && free < stageKiB {
		return fmt.Errorf("insufficient space on /var/tmp: %d MiB free, need %d MiB", free/1024, stageKiB/1024)
	}
	if free, ok := p.FreeKiB["/boot"]; ok && free < stageKiB {
		return fmt.Errorf("insufficient space on /boot: %d MiB free, need %d MiB", free/1024, stageKiB/1024)
	}
	if strat.NeedsGrub && strat.EFIMount != "" {
		grubKiB := grubBytes/1024 + 2048
		if free, ok := p.FreeKiB[strat.EFIMount]; ok && free < grubKiB {
			return fmt.Errorf("insufficient space on ESP %s: %d MiB free, need %d MiB", strat.EFIMount, free/1024, grubKiB/1024)
		}
	}
	return nil
}

func deployStage(client *ssh.Client, sudoPW string, p *probe.Info, strat boot.Strategy, keys []string, timeout int) (*sshutil.EphemeralHostKey, error) {
	baseStage, err := stageDir()
	if err != nil {
		return nil, err
	}
	hostKey, err := sshutil.GenerateEphemeralHostKey()
	if err != nil {
		return nil, err
	}
	fmt.Printf("induo: ephemeral stage host key %s\n", hostKey.Fingerprint)

	initrd, err := buildStageOverlay(keys, p, hostKey, baseStage)
	if err != nil {
		return nil, err
	}

	kernelFile, err := os.Open(filepath.Join(baseStage, "kernel"))
	if err != nil {
		return nil, err
	}
	defer kernelFile.Close()
	kStat, err := kernelFile.Stat()
	if err != nil {
		return nil, err
	}

	var gFile *os.File
	var gSize int64
	if strat.NeedsGrub {
		gFile, err = os.Open(filepath.Join(baseStage, "grub.efi"))
		if err != nil {
			return nil, err
		}
		defer gFile.Close()
		gStat, err := gFile.Stat()
		if err != nil {
			return nil, err
		}
		gSize = gStat.Size()
	}

	if err := checkSpace(p, strat, kStat.Size()+int64(len(initrd)), gSize); err != nil {
		return nil, err
	}

	if _, err := runRemote(client, true, sudoPW, fmt.Sprintf("rm -rf %s", remoteDir)); err != nil {
		return nil, err
	}
	if _, err := runRemote(client, false, "", fmt.Sprintf("mkdir -p %s && chmod 700 %s", remoteDir, remoteDir)); err != nil {
		return nil, err
	}

	if err := uploadFile(client, remoteDir+"/kernel", kernelFile, kStat.Size(), "kernel"); err != nil {
		return nil, err
	}
	if err := uploadFile(client, remoteDir+"/initrd", bytes.NewReader(initrd), int64(len(initrd)), "initrd"); err != nil {
		return nil, err
	}
	if gFile != nil {
		if err := uploadFile(client, remoteDir+"/grub.efi", gFile, gSize, "grub.efi"); err != nil {
			return nil, err
		}
	}

	script := strat.InstallScript(remoteDir, timeout)
	out, err := runRemote(client, true, sudoPW, script)
	if err != nil {
		return nil, fmt.Errorf("install bootloader (%s): %w", strat.Name, err)
	}
	fmt.Printf("induo: armed next boot via %s (%s)\n", strat.Name, strings.TrimSpace(out))

	// Trigger reboot asynchronously; connection drop is expected.
	_, _ = runRemote(client, true, sudoPW, "nohup sh -c 'sleep 1; reboot -f || reboot' </dev/null >/dev/null 2>&1 &")
	return hostKey, nil
}

func waitForAgent(host string, port int, expectedFP string, timeout time.Duration) (*ssh.Client, error) {
	deadline := time.Now().Add(timeout)
	auth := sshutil.LoadAuthMethods()
	addr := net.JoinHostPort(host, strconv.Itoa(port))
	cb := sshutil.PinnedHostKeyCallback(expectedFP)
	start := time.Now()
	sawDrop := false

	for time.Now().Before(deadline) {
		client, err := sshutil.Dial(addr, "root", auth, cb, 5*time.Second)
		if err == nil {
			fmt.Printf("\rinduo: RAM stage ready in %.0fs (host key verified)\n", time.Since(start).Seconds())
			return client, nil
		}
		errMsg := err.Error()
		if strings.Contains(errMsg, "unable to authenticate") {
			fmt.Println()
			return nil, fmt.Errorf("RAM stage reachable on %s, but SSH auth failed: %w", addr, err)
		}
		if strings.Contains(errMsg, "host key mismatch") {
			// Immediately after issuing reboot, the original OS may still accept connections
			// briefly before shutting down. Only fail hard once we've actually seen it drop.
			if sawDrop {
				fmt.Println()
				return nil, fmt.Errorf("unexpected host key after reboot on %s: %w", addr, err)
			}
			fmt.Printf("\rinduo: waiting for original OS on %s to shut down (%ds elapsed)...", addr, int(time.Since(start).Seconds()))
		} else {
			sawDrop = true
			fmt.Printf("\rinduo: waiting for RAM stage on %s (%ds elapsed)...", addr, int(time.Since(start).Seconds()))
		}
		time.Sleep(3 * time.Second)
	}
	fmt.Println()
	return nil, fmt.Errorf("timed out waiting for RAM stage on %s; watchdog will reboot into original OS", addr)
}

func rpcCall(client *ssh.Client, req protocol.Request) (*protocol.Response, error) {
	sess, err := client.NewSession()
	if err != nil {
		return nil, err
	}
	defer sess.Close()

	stdin, err := sess.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := sess.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := sess.RequestSubsystem(protocol.SubsystemName); err != nil {
		return nil, err
	}
	if err := json.NewEncoder(stdin).Encode(req); err != nil {
		return nil, err
	}
	var resp protocol.Response
	if err := json.NewDecoder(stdout).Decode(&resp); err != nil {
		return nil, err
	}
	if !resp.OK {
		return &resp, fmt.Errorf("agent error: %s", resp.Error)
	}
	return &resp, nil
}

func streamWriteDisk(client *ssh.Client, imagePath, disk string, alreadyCompressed bool) (*protocol.Response, error) {
	f, err := os.Open(imagePath)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}

	sess, err := client.NewSession()
	if err != nil {
		return nil, err
	}
	defer sess.Close()

	stdin, err := sess.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := sess.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := sess.RequestSubsystem(protocol.SubsystemName); err != nil {
		return nil, err
	}

	// Always stream zstd over the wire: if the image is raw (e.g. sparse 2G disk1.raw),
	// compress on the fly in Go with zero temp files and zero chunk framing.
	req := protocol.Request{
		Op:         "write-disk",
		Disk:       disk,
		Compressed: true,
		MinBytes:   st.Size(),
	}
	if alreadyCompressed {
		req.MinBytes = 0
	}
	if err := json.NewEncoder(stdin).Encode(req); err != nil {
		return nil, err
	}

	dec := json.NewDecoder(stdout)
	var ack protocol.Response
	if err := dec.Decode(&ack); err != nil {
		return nil, fmt.Errorf("await write ack: %w", err)
	}
	if !ack.OK {
		return nil, fmt.Errorf("agent rejected write: %s", ack.Error)
	}

	mode := "zstd passthrough"
	if !alreadyCompressed {
		mode = "zstd on-the-fly"
	}
	fmt.Printf("induo: watchdog %s, streaming %s -> %s (%s)\n", ack.WatchdogState, filepath.Base(imagePath), disk, mode)

	var copyErr error
	if alreadyCompressed {
		pw := newProgressWriter(stdin, st.Size(), disk)
		_, copyErr = io.CopyBuffer(pw, f, make([]byte, 4*1024*1024))
		pw.Finish()
	} else {
		zw, zErr := zstd.NewWriter(stdin, zstd.WithEncoderLevel(zstd.SpeedDefault))
		if zErr != nil {
			_ = stdin.Close()
			return nil, fmt.Errorf("init zstd encoder: %w", zErr)
		}
		pw := newProgressWriter(zw, st.Size(), disk)
		_, copyErr = io.CopyBuffer(pw, f, make([]byte, 4*1024*1024))
		pw.Finish()
		if closeErr := zw.Close(); copyErr == nil && closeErr != nil {
			copyErr = closeErr
		}
	}
	_ = stdin.Close()
	if copyErr != nil {
		// Check whether the agent sent back an explicit error explaining the early close.
		var done protocol.Response
		if dec.Decode(&done) == nil && !done.OK && done.Error != "" {
			return nil, fmt.Errorf("remote write failed: %s (stream: %v)", done.Error, copyErr)
		}
		return nil, fmt.Errorf("stream image: %w", copyErr)
	}

	var done protocol.Response
	if err := dec.Decode(&done); err != nil {
		return nil, fmt.Errorf("await write completion: %w", err)
	}
	if !done.OK {
		return nil, fmt.Errorf("remote write failed: %s", done.Error)
	}
	return &done, nil
}

func buildDiskoImage(repo, name string) (string, bool, error) {
	attr := fmt.Sprintf(".#nixosConfigurations.%s.config.system.build.diskoImages", name)
	fmt.Printf("induo: building %s...\n", attr)
	cmd := exec.Command("nix", "build", attr, "--no-link", "--print-out-paths")
	cmd.Dir = repo
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil {
		return "", false, fmt.Errorf("nix build %s failed: %w", attr, err)
	}
	outDir := strings.TrimSpace(string(out))
	for _, pat := range []string{"*.zst", "*.raw", "*.img"} {
		matches, _ := filepath.Glob(filepath.Join(outDir, pat))
		if len(matches) > 0 {
			p := matches[0]
			return p, strings.HasSuffix(p, ".zst"), nil
		}
	}
	return "", false, fmt.Errorf("no disk image found in %s", outDir)
}

func waitForPort(host string, port int, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	addr := net.JoinHostPort(host, strconv.Itoa(port))
	start := time.Now()
	for time.Now().Before(deadline) {
		conn, err := net.DialTimeout("tcp", addr, 2*time.Second)
		if err == nil {
			buf := make([]byte, 16)
			_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
			n, _ := conn.Read(buf)
			_ = conn.Close()
			if n >= 4 && string(buf[:4]) == "SSH-" {
				fmt.Printf("\rinduo: NixOS SSH is up on %s in %.0fs\n", addr, time.Since(start).Seconds())
				return true
			}
		}
		fmt.Printf("\rinduo: waiting for NixOS on %s (%ds elapsed)...", addr, int(time.Since(start).Seconds()))
		time.Sleep(3 * time.Second)
	}
	fmt.Println()
	return false
}

type progressWriter struct {
	w       io.Writer
	total   int64
	written atomic.Int64
	label   string
	start   time.Time
	last    time.Time
}

func newProgressWriter(w io.Writer, total int64, label string) *progressWriter {
	now := time.Now()
	return &progressWriter{w: w, total: total, label: label, start: now, last: now}
}

func (p *progressWriter) Write(b []byte) (int, error) {
	n, err := p.w.Write(b)
	if n > 0 {
		cur := p.written.Add(int64(n))
		if time.Since(p.last) >= 200*time.Millisecond {
			p.last = time.Now()
			p.print(cur)
		}
	}
	return n, err
}

func (p *progressWriter) print(cur int64) {
	elapsed := time.Since(p.start).Seconds()
	speed := 0.0
	if elapsed > 0 {
		speed = float64(cur) / elapsed / (1 << 20)
	}
	if p.total > 0 {
		pct := float64(cur) * 100 / float64(p.total)
		fmt.Printf("\r  %-14s %5.1f%%  %.1f / %.1f MiB  (%.1f MiB/s)", p.label, pct, float64(cur)/(1<<20), float64(p.total)/(1<<20), speed)
	} else {
		fmt.Printf("\r  %-14s %.1f MiB  (%.1f MiB/s)", p.label, float64(cur)/(1<<20), speed)
	}
}

func (p *progressWriter) Finish() {
	p.print(p.written.Load())
	fmt.Println()
}

type multiStringFlag []string

func (m *multiStringFlag) String() string     { return strings.Join(*m, ",") }
func (m *multiStringFlag) Set(v string) error { *m = append(*m, v); return nil }

func flagWasSet(fs *flag.FlagSet, name string) bool {
	found := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == name {
			found = true
		}
	})
	return found
}

func probeRemote(client *ssh.Client, sudoPW string) (*probe.Info, error) {
	// Use sudo when available so root-only /boot (fmask/dmask 0077) can be inspected.
	raw, err := runRemote(client, true, sudoPW, probe.Script)
	if err != nil {
		raw, err = runRemote(client, false, "", probe.Script)
		if err != nil {
			return nil, err
		}
	}
	return probe.Parse(raw)
}

func parseArgsFlexible(fs *flag.FlagSet, args []string) error {
	var flags, positional []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			positional = append(positional, args[i+1:]...)
			break
		}
		if strings.HasPrefix(a, "-") && a != "-" {
			flags = append(flags, a)
			name := strings.TrimLeft(a, "-")
			if !strings.Contains(name, "=") {
				if f := fs.Lookup(name); f != nil {
					if bf, ok := f.Value.(interface{ IsBoolFlag() bool }); !ok || !bf.IsBoolFlag() {
						if i+1 < len(args) {
							i++
							flags = append(flags, args[i])
						}
					}
				}
			}
			continue
		}
		positional = append(positional, a)
	}
	return fs.Parse(append(flags, positional...))
}

func cmdProbe(args []string) error {
	fs := flag.NewFlagSet("probe", flag.ContinueOnError)
	port := fs.Int("p", 22, "SSH port")
	asJSON := fs.Bool("json", false, "Emit JSON output")
	if err := parseArgsFlexible(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("usage: induo probe [-p port] [--json] <target>")
	}
	t := parseTarget(fs.Arg(0), *port, flagWasSet(fs, "p"))
	client, sudoPW, err := connectSource(t)
	if err != nil {
		return err
	}
	defer client.Close()

	info, err := probeRemote(client, sudoPW)
	if err != nil {
		return err
	}
	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(info)
	}
	strat, stratErr := boot.Select(info)
	printProbe(info, strat, stratErr)
	return nil
}

func cmdInit(args []string) error {
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	port := fs.Int("p", 22, "SSH port")
	nameFlag := fs.String("name", "", "Flake host attribute name")
	diskFlag := fs.String("disk", "", "Target disk device")
	minimal := fs.Bool("minimal", false, "Generate minimal appliance profile")
	force := fs.Bool("force", false, "Overwrite existing host files")
	dryRun := fs.Bool("dry-run", false, "Print generated files without writing")
	var keyFlags multiStringFlag
	fs.Var(&keyFlags, "key", "Authorized SSH public key or path (repeatable)")
	if err := parseArgsFlexible(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("usage: induo init [flags] <target>")
	}

	repo, err := findRepo()
	if err != nil {
		return err
	}
	t := parseTarget(fs.Arg(0), *port, flagWasSet(fs, "p"))
	name, err := hostAttrName(*nameFlag, t.Host)
	if err != nil {
		return err
	}

	client, sudoPW, err := connectSource(t)
	if err != nil {
		return err
	}
	defer client.Close()

	info, err := probeRemote(client, sudoPW)
	if err != nil {
		return err
	}
	strat, stratErr := boot.Select(info)
	printProbe(info, strat, stratErr)

	sv, err := resolveStateVersion(repo)
	if err != nil {
		return err
	}
	keys := []string{}
	if len(keyFlags) > 0 {
		keys, err = loadKeys(repo, name, keyFlags)
		if err != nil {
			return err
		}
	}

	defNix, err := gen.Render(info, gen.Options{
		Name:         name,
		Disk:         *diskFlag,
		StateVersion: sv,
		Minimal:      *minimal,
		Keys:         keys,
		TCPPorts:     []int{22},
	})
	if err != nil {
		return err
	}

	if *dryRun {
		fmt.Printf("=== modules/hosts/%s/default.nix ===\n%s", name, defNix)
		return nil
	}

	hostDir := filepath.Join(repo, "modules", "hosts", name)
	defPath := filepath.Join(hostDir, "default.nix")
	if !*force {
		if _, err := os.Stat(defPath); err == nil {
			return fmt.Errorf("%s already exists (pass --force to overwrite)", defPath)
		}
	}
	if err := os.MkdirAll(hostDir, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(defPath, []byte(defNix), 0o644); err != nil {
		return err
	}
	_ = exec.Command("git", "-C", repo, "add", "-N", defPath).Run()
	fmt.Printf("induo: wrote %s\n", defPath)
	fmt.Printf("next: induo deploy %s --name %s --plan\n", t.Raw, name)
	return nil
}

func cmdStage(args []string) error {
	fs := flag.NewFlagSet("stage", flag.ContinueOnError)
	port := fs.Int("p", 22, "SSH port")
	timeout := fs.Int("timeout", 180, "Watchdog lease timeout in seconds")
	plan := fs.Bool("plan", false, "Print boot strategy without rebooting")
	var keyFlags multiStringFlag
	fs.Var(&keyFlags, "key", "Authorized SSH public key or path (repeatable)")
	if err := parseArgsFlexible(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("usage: induo stage [flags] <target>")
	}

	t := parseTarget(fs.Arg(0), *port, flagWasSet(fs, "p"))
	client, sudoPW, err := connectSource(t)
	if err != nil {
		return err
	}
	defer client.Close()

	info, err := probeRemote(client, sudoPW)
	if err != nil {
		return err
	}
	strat, err := boot.Select(info)
	printProbe(info, strat, err)
	if err != nil {
		return err
	}
	if *plan {
		fmt.Println("induo: plan only — no changes made")
		return nil
	}

	keys, err := loadKeys("", "", keyFlags)
	if err != nil {
		return err
	}
	hk, err := deployStage(client, sudoPW, info, strat, keys, *timeout)
	if err != nil {
		return err
	}
	agentClient, err := waitForAgent(t.Host, 22, hk.Fingerprint, 300*time.Second)
	if err != nil {
		return err
	}
	defer agentClient.Close()

	resp, err := rpcCall(agentClient, protocol.Request{Op: "probe"})
	if err != nil {
		return err
	}
	fmt.Printf("induo: stage live (%s, %d MiB avail, watchdog=%s %ds)\n",
		resp.Stage.Arch, resp.Stage.MemAvailBytes/(1<<20), resp.Stage.WatchdogState, resp.Stage.WatchdogLeft)
	return nil
}

func cmdDeploy(args []string) error {
	fs := flag.NewFlagSet("deploy", flag.ContinueOnError)
	port := fs.Int("p", 22, "SSH port")
	nameFlag := fs.String("name", "", "Flake host attribute name")
	diskFlag := fs.String("disk", "", "Target disk to overwrite")
	timeout := fs.Int("timeout", 180, "Watchdog lease timeout in seconds")
	plan := fs.Bool("plan", false, "Show execution plan without modifying target")
	noKixKey := fs.Bool("no-kix-key", false, "Skip automatic kix PQ host key generation, sealing, and injection")
	rotateKixKey := fs.Bool("rotate-kix-key", false, "Allow rotating an existing kix host pubkey")
	var keyFlags multiStringFlag
	fs.Var(&keyFlags, "key", "Authorized SSH public key or path (repeatable)")
	if err := parseArgsFlexible(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("usage: induo deploy [flags] <target>")
	}

	repo, err := findRepo()
	if err != nil {
		return err
	}
	t := parseTarget(fs.Arg(0), *port, flagWasSet(fs, "p"))
	name, err := hostAttrName(*nameFlag, t.Host)
	if err != nil {
		return err
	}

	kixCfg, err := loadKixConfig(repo, name)
	if err != nil {
		return err
	}
	pubPath := ""
	var cacheFiles []string
	cacheDesc := ""
	pubExists := false
	if kixCfg.Enabled {
		pubPath = kixCfg.pubPath(repo)
		cacheFiles = kixCfg.hostCacheFiles(repo)
		cacheDesc = relDisplay(repo, cacheFiles[0]) + ", " + relDisplay(repo, cacheFiles[1])
		if _, err := os.Stat(pubPath); err == nil {
			pubExists = true
		}
	}

	client, sudoPW, err := connectSource(t)
	if err != nil {
		return err
	}
	defer client.Close()

	info, err := probeRemote(client, sudoPW)
	if err != nil {
		return err
	}
	strat, stratErr := boot.Select(info)
	printProbe(info, strat, stratErr)
	if stratErr != nil {
		return stratErr
	}

	disk := *diskFlag
	if disk == "" {
		disk = info.RootDisk
	}
	if disk == "" {
		return fmt.Errorf("could not determine target disk; pass --disk")
	}

	manageKix := kixCfg.Enabled && !*noKixKey
	var kixPlan string
	switch {
	case !kixCfg.Enabled:
		kixPlan = "disabled (host has no kix module)"
	case *noKixKey:
		kixPlan = "skip (--no-kix-key)"
	case pubExists && !*rotateKixKey:
		kixPlan = fmt.Sprintf("BLOCKED: %s already exists (pass --rotate-kix-key to rotate or --no-kix-key to skip)", relDisplay(repo, pubPath))
	case pubExists:
		kixPlan = fmt.Sprintf("rotate PQ key -> %s, seal %s, inject %s", relDisplay(repo, pubPath), cacheDesc, kixCfg.HostKeyPath)
	default:
		kixPlan = fmt.Sprintf("generate PQ key -> %s, seal %s, inject %s", relDisplay(repo, pubPath), cacheDesc, kixCfg.HostKeyPath)
	}

	fmt.Printf("\nPlan:\n  host        : %s\n  disk        : %s (WILL BE OVERWRITTEN)\n  boot        : %s\n  kix key     : %s\n  transport   : direct SSH stream (zstd -> block device, no kexec)\n", name, disk, strat.Summary, kixPlan)
	if *plan {
		return nil
	}

	if manageKix && pubExists && !*rotateKixKey {
		return fmt.Errorf("%s already exists; pass --rotate-kix-key to overwrite it or --no-kix-key to skip", relDisplay(repo, pubPath))
	}

	var kixHostKey *kixPQKey
	var txn *kixTxn
	sigCh := make(chan os.Signal, 1)
	if manageKix {
		txn, err = beginKixTxn(repo, kixCfg)
		if err != nil {
			return err
		}
		rollback := func() {
			ran, rbErr := txn.Rollback()
			if rbErr != nil {
				fmt.Fprintf(os.Stderr, "induo: warning: %v\n", rbErr)
				return
			}
			if ran {
				fmt.Fprintf(os.Stderr, "induo: rolled back %s and %s\n", relDisplay(repo, pubPath), cacheDesc)
			}
		}
		defer rollback()

		doneSig := make(chan struct{})
		defer close(doneSig)
		signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
		defer signal.Stop(sigCh)
		go func() {
			select {
			case sig := <-sigCh:
				rollback()
				fmt.Fprintf(os.Stderr, "induo: interrupted by %s\n", sig)
				os.Exit(130)
			case <-doneSig:
			}
		}()

		kixHostKey, err = generateKixPQKey()
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(pubPath), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(pubPath, []byte(kixHostKey.PublicKey+"\n"), 0o644); err != nil {
			return err
		}
		_ = exec.Command("git", "-C", repo, "add", "-N", pubPath).Run()
		fmt.Printf("induo: wrote fresh PQ kix host pubkey to %s (%s)\n", relDisplay(repo, pubPath), kixHostKey.PublicKey)

		fmt.Printf("induo: running nix run .#kix-seal -- --host %s...\n", kixCfg.HostName)
		sealCmd := exec.Command("nix", "run", ".#kix-seal", "--", "--host", kixCfg.HostName)
		sealCmd.Dir = repo
		sealCmd.Stdin = os.Stdin
		sealCmd.Stdout = os.Stdout
		sealCmd.Stderr = os.Stderr
		if err := sealCmd.Run(); err != nil {
			return fmt.Errorf("kix-seal failed: %w", err)
		}
		// Mark newly generated sealed cache files intent-to-add so Nix flake evaluation sees them.
		addArgs := append([]string{"-C", repo, "add", "-N", "--"}, cacheFiles...)
		_ = exec.Command("git", addArgs...).Run()
	}

	keys, err := loadKeys(repo, name, keyFlags)
	if err != nil {
		return err
	}
	imgPath, compressed, err := buildDiskoImage(repo, name)
	if err != nil {
		return err
	}

	hk, err := deployStage(client, sudoPW, info, strat, keys, *timeout)
	if err != nil {
		return err
	}
	_ = client.Close()

	agentClient, err := waitForAgent(t.Host, 22, hk.Fingerprint, 300*time.Second)
	if err != nil {
		return err
	}
	defer agentClient.Close()

	// Heartbeat loop keeps the watchdog alive until write-disk locks it.
	stopHB := make(chan struct{})
	go func() {
		tick := time.NewTicker(15 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-stopHB:
				return
			case <-tick.C:
				_, _ = rpcCall(agentClient, protocol.Request{Op: "heartbeat"})
			}
		}
	}()

	done, err := streamWriteDisk(agentClient, imgPath, disk, compressed)
	close(stopHB)
	if err != nil {
		return err
	}
	fmt.Printf("induo: wrote %.1f MiB (sha256=%s, gpt_valid=%v)\n",
		float64(done.BytesWritten)/(1<<20), done.SHA256[:16], done.GPTValid)

	if kixHostKey != nil {
		injResp, err := rpcCall(agentClient, protocol.Request{
			Op:   "inject-files",
			Disk: disk,
			Files: []protocol.InjectFile{
				{
					Path: kixCfg.HostKeyPath,
					Mode: 0o600,
					Data: kixHostKey.PrivateKey,
				},
			},
		})
		if err != nil {
			return fmt.Errorf("inject kix host key: %w", err)
		}
		txn.Commit()
		fmt.Printf("induo: injected %d file(s) (%s, %s)\n", injResp.InjectedCount, kixCfg.HostKeyPath, kixHostKey.PublicKey)
	}

	if _, err := rpcCall(agentClient, protocol.Request{Op: "reboot"}); err != nil {
		return err
	}
	time.Sleep(3 * time.Second)
	if waitForPort(t.Host, 22, 600*time.Second) {
		fmt.Printf("induo: %s is up: ssh root@%s\n", name, t.Host)
	} else {
		fmt.Println("induo: timed out waiting for NixOS SSH; check provider console")
	}
	return nil
}
