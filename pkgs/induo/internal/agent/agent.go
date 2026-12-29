// Package agent implements the minimal RAM-stage daemon compiled directly into
// the induo binary. It embeds an x/crypto/ssh server (replacing Dropbear),
// exposes a typed JSON-RPC subsystem (induo-rpc@v1), streams zstd-compressed
// disk images directly to block devices with constant memory usage, and runs
// a two-phase lease watchdog (auto-reboot before write; locked once writing).
package agent

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/klauspost/compress/zstd"
	"github.com/ocfox/induo/internal/protocol"
	"golang.org/x/crypto/ssh"
)

const (
	defaultHostKeyPath = "/etc/induo/host_ed25519"
	defaultAuthKeyPath = "/root/.ssh/authorized_keys"
	defaultListenAddr  = ":22"
	defaultWatchdog    = 180 * time.Second
)

// WatchdogState represents the lifecycle of the RAM stage safety timer.
type WatchdogState string

const (
	WatchdogArmed  WatchdogState = "armed"
	WatchdogLocked WatchdogState = "locked"
)

type watchdog struct {
	mu       sync.Mutex
	duration time.Duration
	deadline time.Time
	state    WatchdogState
}

func newWatchdog(d time.Duration) *watchdog {
	return &watchdog{
		duration: d,
		deadline: time.Now().Add(d),
		state:    WatchdogArmed,
	}
}

func (w *watchdog) renew() WatchdogState {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.state == WatchdogArmed {
		w.deadline = time.Now().Add(w.duration)
	}
	return w.state
}

func (w *watchdog) lock() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.state = WatchdogLocked
}

func (w *watchdog) snapshot() (WatchdogState, int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.state == WatchdogLocked {
		return w.state, -1
	}
	left := int(time.Until(w.deadline).Seconds())
	if left < 0 {
		left = 0
	}
	return w.state, left
}

func (w *watchdog) run() {
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	for range t.C {
		state, left := w.snapshot()
		if state == WatchdogArmed && left <= 0 {
			log.Println("induo-agent: watchdog lease expired, restoring bootloader and rebooting...")
			tryRestoreLimine()
			syscall.Sync()
			_ = syscall.Reboot(syscall.LINUX_REBOOT_CMD_RESTART)
			return
		}
	}
}

func parseWatchdogTimeout() time.Duration {
	data, err := os.ReadFile("/proc/cmdline")
	if err != nil {
		return defaultWatchdog
	}
	for _, arg := range strings.Fields(string(data)) {
		if val, ok := strings.CutPrefix(arg, "induo.timeout="); ok {
			if sec, err := strconv.Atoi(val); err == nil && sec >= 30 {
				return time.Duration(sec) * time.Second
			}
		}
	}
	return defaultWatchdog
}

// Run starts the RAM-stage SSH + RPC server.
func Run() error {
	hostKeyPEM, err := os.ReadFile(defaultHostKeyPath)
	if err != nil {
		return fmt.Errorf("read host key %s: %w", defaultHostKeyPath, err)
	}
	hostSigner, err := ssh.ParsePrivateKey(hostKeyPEM)
	if err != nil {
		return fmt.Errorf("parse host key: %w", err)
	}

	authorized, err := loadAuthorizedKeys(defaultAuthKeyPath)
	if err != nil {
		return fmt.Errorf("load authorized keys %s: %w", defaultAuthKeyPath, err)
	}

	wd := newWatchdog(parseWatchdogTimeout())
	go wd.run()

	cfg := &ssh.ServerConfig{
		PublicKeyCallback: func(_ ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			if authorized[string(key.Marshal())] {
				return &ssh.Permissions{}, nil
			}
			return nil, fmt.Errorf("unauthorized key")
		},
	}
	cfg.AddHostKey(hostSigner)

	ln, err := net.Listen("tcp", defaultListenAddr)
	if err != nil {
		return fmt.Errorf("listen %s: %w", defaultListenAddr, err)
	}
	log.Printf("induo-agent: listening on %s (fingerprint %s)", defaultListenAddr, ssh.FingerprintSHA256(hostSigner.PublicKey()))

	for {
		conn, err := ln.Accept()
		if err != nil {
			log.Printf("accept error: %v", err)
			continue
		}
		go handleConn(conn, cfg, wd)
	}
}

func loadAuthorizedKeys(path string) (map[string]bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	keys := make(map[string]bool)
	for len(data) > 0 {
		pub, _, _, rest, err := ssh.ParseAuthorizedKey(data)
		if err != nil {
			// Skip trailing whitespace / comments safely.
			if idx := bytes.IndexByte(data, '\n'); idx >= 0 {
				data = data[idx+1:]
				continue
			}
			break
		}
		keys[string(pub.Marshal())] = true
		data = rest
	}
	if len(keys) == 0 {
		return nil, fmt.Errorf("no valid authorized keys found")
	}
	return keys, nil
}

func handleConn(raw net.Conn, cfg *ssh.ServerConfig, wd *watchdog) {
	defer raw.Close()
	_, chans, reqs, err := ssh.NewServerConn(raw, cfg)
	if err != nil {
		log.Printf("ssh handshake failed: %v", err)
		return
	}
	go ssh.DiscardRequests(reqs)

	for newCh := range chans {
		if newCh.ChannelType() != "session" {
			_ = newCh.Reject(ssh.UnknownChannelType, "only session channels supported")
			continue
		}
		ch, chReqs, err := newCh.Accept()
		if err != nil {
			continue
		}
		go handleSession(ch, chReqs, wd)
	}
}

func handleSession(ch ssh.Channel, reqs <-chan *ssh.Request, wd *watchdog) {
	defer ch.Close()
	for req := range reqs {
		switch req.Type {
		case "subsystem":
			if len(req.Payload) < 4 {
				_ = req.Reply(false, nil)
				continue
			}
			nameLen := int(req.Payload[0])<<24 | int(req.Payload[1])<<16 | int(req.Payload[2])<<8 | int(req.Payload[3])
			if len(req.Payload) < 4+nameLen {
				_ = req.Reply(false, nil)
				continue
			}
			name := string(req.Payload[4 : 4+nameLen])
			if name == protocol.SubsystemName {
				_ = req.Reply(true, nil)
				handleRPC(ch, wd)
				return
			}
			_ = req.Reply(false, nil)

		case "exec":
			if len(req.Payload) < 4 {
				_ = req.Reply(false, nil)
				continue
			}
			cmdLen := int(req.Payload[0])<<24 | int(req.Payload[1])<<16 | int(req.Payload[2])<<8 | int(req.Payload[3])
			cmdStr := string(req.Payload[4 : 4+cmdLen])
			_ = req.Reply(true, nil)
			runShell(ch, cmdStr)
			return

		case "shell":
			_ = req.Reply(true, nil)
			runShell(ch, "")
			return

		case "pty-req":
			_ = req.Reply(true, nil)

		default:
			if req.WantReply {
				_ = req.Reply(false, nil)
			}
		}
	}
}

func runShell(ch ssh.Channel, command string) {
	var cmd *exec.Cmd
	if command != "" {
		cmd = exec.Command("/bin/sh", "-c", command)
	} else {
		cmd = exec.Command("/bin/sh", "-i")
	}
	cmd.Stdin = ch
	cmd.Stdout = ch
	cmd.Stderr = ch.Stderr()
	err := cmd.Run()
	status := uint32(0)
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			status = uint32(exitErr.ExitCode())
		} else {
			status = 1
		}
	}
	_, _ = ch.SendRequest("exit-status", false, []byte{byte(status >> 24), byte(status >> 16), byte(status >> 8), byte(status)})
}

func handleRPC(ch ssh.Channel, wd *watchdog) {
	br := bufio.NewReader(ch)
	enc := json.NewEncoder(ch)

	line, err := br.ReadBytes('\n')
	if err != nil && len(line) == 0 {
		_ = enc.Encode(protocol.Response{OK: false, Error: err.Error()})
		return
	}
	var req protocol.Request
	if err := json.Unmarshal(bytes.TrimSpace(line), &req); err != nil {
		_ = enc.Encode(protocol.Response{OK: false, Error: err.Error()})
		return
	}

	switch req.Op {
	case "probe":
		state, left := wd.snapshot()
		total, avail := readMemInfo()
		_ = enc.Encode(protocol.Response{
			OK: true,
			Stage: &protocol.StageInfo{
				Arch:          runtime.GOARCH,
				MemTotalBytes: total,
				MemAvailBytes: avail,
				Disks:         listDisks(),
				WatchdogState: string(state),
				WatchdogLeft:  left,
			},
		})

	case "heartbeat":
		state := wd.renew()
		_ = enc.Encode(protocol.Response{
			OK:            true,
			WatchdogState: string(state),
		})

	case "write-disk":
		// Acknowledge readiness so the client can immediately stream raw/zstd bytes
		// over the exact same SSH channel without any chunk framing overhead.
		resp := handleWriteDisk(req, br, wd, enc)
		_ = enc.Encode(resp)

	case "inject-files":
		resp := handleInjectFiles(req)
		_ = enc.Encode(resp)

	case "reboot":
		state, _ := wd.snapshot()
		_ = enc.Encode(protocol.Response{OK: true})
		go func() {
			time.Sleep(250 * time.Millisecond)
			if state == WatchdogArmed {
				tryRestoreLimine()
			}
			syscall.Sync()
			_ = syscall.Reboot(syscall.LINUX_REBOOT_CMD_RESTART)
		}()

	default:
		_ = enc.Encode(protocol.Response{OK: false, Error: "unknown op: " + req.Op})
	}
}

func handleWriteDisk(req protocol.Request, stream io.Reader, wd *watchdog, enc *json.Encoder) protocol.Response {
	if req.Disk == "" || !strings.HasPrefix(req.Disk, "/dev/") {
		return protocol.Response{OK: false, Error: "invalid target disk path"}
	}
	diskSize := blockDeviceSize(req.Disk)
	if diskSize == 0 {
		return protocol.Response{OK: false, Error: fmt.Sprintf("block device %s not found or zero size", req.Disk)}
	}
	if req.MinBytes > 0 && diskSize < req.MinBytes {
		return protocol.Response{
			OK:    false,
			Error: fmt.Sprintf("disk %s (%d bytes) is smaller than image (%d bytes)", req.Disk, diskSize, req.MinBytes),
		}
	}

	f, err := os.OpenFile(req.Disk, os.O_RDWR, 0)
	if err != nil {
		return protocol.Response{OK: false, Error: fmt.Sprintf("open %s: %v", req.Disk, err)}
	}
	defer f.Close()

	// Point of no return: lock the watchdog so a slow write never triggers reboot.
	wd.lock()
	if err := enc.Encode(protocol.Response{OK: true, WatchdogState: string(WatchdogLocked)}); err != nil {
		return protocol.Response{OK: false, Error: err.Error()}
	}

	var src io.Reader = stream
	var zr *zstd.Decoder
	if req.Compressed {
		zr, err = zstd.NewReader(stream, zstd.WithDecoderConcurrency(0), zstd.WithDecoderLowmem(true))
		if err != nil {
			return protocol.Response{OK: false, Error: fmt.Sprintf("init zstd decoder: %v", err)}
		}
		defer zr.Close()
		src = zr
	}

	hasher := sha256.New()
	buf := make([]byte, 4*1024*1024)
	written, err := io.CopyBuffer(f, io.TeeReader(src, hasher), buf)
	if err != nil {
		return protocol.Response{OK: false, Error: fmt.Sprintf("stream write failed after %d bytes: %v", written, err)}
	}
	if err := f.Sync(); err != nil {
		return protocol.Response{OK: false, Error: fmt.Sprintf("fsync failed: %v", err)}
	}
	syscall.Sync()

	// Verify GPT signature ("EFI PART") at LBA 1 (offset 512).
	gptValid := false
	sig := make([]byte, 8)
	if _, err := f.ReadAt(sig, 512); err == nil && string(sig) == "EFI PART" {
		gptValid = true
	}

	return protocol.Response{
		OK:           true,
		BytesWritten: written,
		SHA256:       hex.EncodeToString(hasher.Sum(nil)),
		GPTValid:     gptValid,
	}
}

func handleInjectFiles(req protocol.Request) protocol.Response {
	if req.Disk == "" || !strings.HasPrefix(req.Disk, "/dev/") {
		return protocol.Response{OK: false, Error: "invalid target disk path"}
	}
	if len(req.Files) == 0 {
		return protocol.Response{OK: true, InjectedCount: 0}
	}

	// Ask kernel to re-read the freshly written partition table.
	if f, err := os.OpenFile(req.Disk, os.O_RDONLY, 0); err == nil {
		_, _, _ = syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), 0x125f, 0) // BLKRRPART
		_ = f.Close()
	}
	_ = exec.Command("mdev", "-s").Run()
	_ = exec.Command("modprobe", "ext4").Run()
	_ = exec.Command("modprobe", "btrfs").Run()
	time.Sleep(500 * time.Millisecond)

	const mnt = "/tmp/induo-inject"
	_ = os.MkdirAll(mnt, 0o700)

	// Collect candidate partitions for this disk (e.g. nvme0n1p3, vda3, sda3).
	base := filepath.Base(req.Disk)
	all, _ := filepath.Glob(filepath.Join("/dev", base+"*"))
	var parts []string
	for _, p := range all {
		if p == req.Disk {
			continue
		}
		if fi, err := os.Stat(p); err == nil && (fi.Mode()&os.ModeDevice) != 0 {
			parts = append(parts, p)
		}
	}
	// Prefer higher partition numbers (typical rootfs comes after ESP/BIOS boot).
	for i, j := 0, len(parts)-1; i < j; i, j = i+1, j-1 {
		parts[i], parts[j] = parts[j], parts[i]
	}

	var mounted string
	for _, part := range parts {
		for _, fstype := range []string{"ext4", "btrfs"} {
			if err := exec.Command("mount", "-t", fstype, part, mnt).Run(); err == nil {
				mounted = part
				break
			}
		}
		if mounted != "" {
			break
		}
	}
	if mounted == "" {
		return protocol.Response{OK: false, Error: fmt.Sprintf("could not mount root partition on %s (candidates: %v)", req.Disk, parts)}
	}
	defer func() {
		syscall.Sync()
		_ = exec.Command("umount", mnt).Run()
	}()

	// Support both flat rootfs (ext4) and btrfs /rootfs subvolume layout.
	rootPrefix := mnt
	for _, sub := range []string{"rootfs", "@"} {
		cand := filepath.Join(mnt, sub)
		if info, err := os.Stat(filepath.Join(cand, "nix")); err == nil && info.IsDir() {
			rootPrefix = cand
			break
		}
	}

	count := 0
	for _, file := range req.Files {
		rel := strings.TrimPrefix(filepath.Clean(file.Path), "/")
		if rel == "" || strings.HasPrefix(rel, "..") {
			return protocol.Response{OK: false, Error: fmt.Sprintf("invalid inject path %q", file.Path)}
		}
		dst := filepath.Join(rootPrefix, rel)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return protocol.Response{OK: false, Error: fmt.Sprintf("mkdir for %s: %v", file.Path, err)}
		}
		mode := os.FileMode(file.Mode)
		if mode == 0 {
			mode = 0o600
		}
		tmp := dst + ".induo-tmp"
		if err := os.WriteFile(tmp, file.Data, mode); err != nil {
			return protocol.Response{OK: false, Error: fmt.Sprintf("write %s: %v", file.Path, err)}
		}
		if err := os.Chmod(tmp, mode); err != nil {
			_ = os.Remove(tmp)
			return protocol.Response{OK: false, Error: fmt.Sprintf("chmod %s: %v", file.Path, err)}
		}
		if f, err := os.OpenFile(tmp, os.O_RDONLY, 0); err == nil {
			_ = f.Sync()
			_ = f.Close()
		}
		if err := os.Rename(tmp, dst); err != nil {
			_ = os.Remove(tmp)
			return protocol.Response{OK: false, Error: fmt.Sprintf("rename %s: %v", file.Path, err)}
		}
		count++
	}

	return protocol.Response{OK: true, InjectedCount: count}
}

func blockDeviceSize(path string) int64 {
	name := filepath.Base(path)
	data, err := os.ReadFile(filepath.Join("/sys/block", name, "size"))
	if err != nil {
		return 0
	}
	sectors, err := strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64)
	if err != nil {
		return 0
	}
	return sectors * 512
}

func listDisks() []protocol.Disk {
	entries, err := os.ReadDir("/sys/block")
	if err != nil {
		return nil
	}
	var out []protocol.Disk
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, "loop") || strings.HasPrefix(name, "ram") ||
			strings.HasPrefix(name, "zram") || strings.HasPrefix(name, "sr") ||
			strings.HasPrefix(name, "dm-") {
			continue
		}
		sz := blockDeviceSize("/dev/" + name)
		if sz == 0 {
			continue
		}
		modelBytes, _ := os.ReadFile(filepath.Join("/sys/block", name, "device", "model"))
		out = append(out, protocol.Disk{
			Path:      "/dev/" + name,
			SizeBytes: sz,
			Model:     strings.TrimSpace(string(modelBytes)),
		})
	}
	return out
}

func tryRestoreLimine() {
	const mnt = "/tmp/induo-restore"
	_ = os.MkdirAll(mnt, 0o700)
	_ = exec.Command("modprobe", "vfat").Run()
	_ = exec.Command("modprobe", "nls_cp437").Run()
	_ = exec.Command("modprobe", "nls_iso8859_1").Run()

	matches, _ := filepath.Glob("/dev/*")
	for _, dev := range matches {
		base := filepath.Base(dev)
		if !(strings.HasPrefix(base, "nvme") && strings.Contains(base, "p")) &&
			!(strings.HasPrefix(base, "vd") && len(base) > 3) &&
			!(strings.HasPrefix(base, "sd") && len(base) > 3) {
			continue
		}
		if err := exec.Command("mount", "-t", "vfat", dev, mnt).Run(); err != nil {
			continue
		}
		restored := false
		for _, rel := range []string{"limine/limine.conf", "limine.conf", "limine.cfg", "EFI/limine/limine.conf"} {
			conf := filepath.Join(mnt, rel)
			bak := conf + ".induo-bak"
			if _, err := os.Stat(bak); err == nil {
				if err := os.Rename(bak, conf); err == nil {
					log.Printf("induo-agent: restored %s from backup on %s", rel, dev)
					restored = true
				}
			}
		}
		if restored {
			_ = os.RemoveAll(filepath.Join(mnt, "induo"))
		}
		_ = exec.Command("umount", mnt).Run()
		if restored {
			return
		}
	}
}

func readMemInfo() (total, avail int64) {
	data, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0, 0
	}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		kb, err := strconv.ParseInt(fields[1], 10, 64)
		if err != nil {
			continue
		}
		switch fields[0] {
		case "MemTotal:":
			total = kb * 1024
		case "MemAvailable:":
			avail = kb * 1024
		}
	}
	return total, avail
}
