package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

type PresencePayload struct {
	Kind      string       `json:"kind"`
	Status    string       `json:"status"` // "online" | "idle"
	Online    bool         `json:"online"`
	Spotify   *SpotifyData `json:"spotify"`
	Desktop   any          `json:"desktop"`
	UpdatedAt int64        `json:"updated_at"`
}

type IncomingMessage struct {
	Kind   string `json:"kind"`
	Active bool   `json:"active"`
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func readSecret(secretFlag, secretFileFlag string) string {
	if secretFlag != "" {
		return secretFlag
	}
	file := secretFileFlag
	if file == "" {
		file = os.Getenv("LIVED_SECRET_FILE")
	}
	if file != "" {
		if data, err := os.ReadFile(file); err == nil {
			return strings.TrimSpace(string(data))
		} else {
			log.Printf("[lived] warning: failed to read secret file %s: %v", file, err)
		}
	}
	return os.Getenv("LIVED_SECRET")
}

func isSwaylocked() bool {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return false
	}
	for _, e := range entries {
		name := e.Name()
		if !e.IsDir() || len(name) == 0 || name[0] < '0' || name[0] > '9' {
			continue
		}
		if comm, err := os.ReadFile(filepath.Join("/proc", name, "comm")); err == nil && strings.TrimSpace(string(comm)) == "swaylock" {
			return true
		}
	}
	return false
}

func ensureSessionEnv() {
	runtimeDir := os.Getenv("XDG_RUNTIME_DIR")
	if runtimeDir == "" {
		runtimeDir = fmt.Sprintf("/run/user/%d", os.Getuid())
		_ = os.Setenv("XDG_RUNTIME_DIR", runtimeDir)
	}
	if os.Getenv("DBUS_SESSION_BUS_ADDRESS") == "" {
		busPath := filepath.Join(runtimeDir, "bus")
		if _, err := os.Stat(busPath); err == nil {
			_ = os.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path="+busPath)
		}
	}
}

func buildSnapshot(idle, locked bool, sp *SpotifyData) PresencePayload {
	status := "online"
	if idle || locked {
		status = "idle"
	}
	return PresencePayload{
		Kind:      "state",
		Status:    status,
		Online:    status == "online",
		Spotify:   sp,
		Desktop:   nil,
		UpdatedAt: time.Now().UnixMilli(),
	}
}

type presenceState struct {
	mu          sync.Mutex
	waylandIdle bool
	locked      bool
	spotify     *SpotifyData
	changedCh   chan struct{}
}

func (p *presenceState) notify() {
	select {
	case p.changedCh <- struct{}{}:
	default:
	}
}

func (p *presenceState) snapshot() PresencePayload {
	p.mu.Lock()
	idle, locked, sp := p.waylandIdle, p.locked, p.spotify
	p.mu.Unlock()
	return buildSnapshot(idle, locked, sp)
}

func main() {
	ensureSessionEnv()
	endpointFlag := flag.String("endpoint", envOr("LIVED_ENDPOINT", "wss://live.s4r.in/presence/push"), "WebSocket push endpoint")
	secretFlag := flag.String("secret", "", "Bearer secret")
	secretFileFlag := flag.String("secret-file", "", "Path to file containing Bearer secret")
	idleFlag := flag.Int("idle-timeout", 300, "Wayland idle timeout in seconds")
	printFlag := flag.Bool("print", false, "Print current snapshot JSON and exit")
	flag.Parse()

	if v := os.Getenv("LIVED_IDLE_SECONDS"); v != "" {
		if iv, err := strconv.Atoi(v); err == nil && iv > 0 {
			*idleFlag = iv
		}
	}
	if *idleFlag <= 0 {
		*idleFlag = 300
	}

	if *printFlag {
		b, _ := json.MarshalIndent(buildSnapshot(false, isSwaylocked(), querySpotifyOnce()), "", "  ")
		fmt.Println(string(b))
		return
	}

	state := &presenceState{
		locked:    isSwaylocked(),
		spotify:   querySpotifyOnce(),
		changedCh: make(chan struct{}, 1),
	}

	idleCh := make(chan bool, 4)
	spotifyCh := make(chan *SpotifyData, 8)
	go watchWaylandIdle(uint32(*idleFlag)*1000, idleCh)
	go watchSpotify(spotifyCh)

	stopCh := make(chan struct{})
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)

	go func() {
		lockTicker := time.NewTicker(5 * time.Second)
		defer lockTicker.Stop()
		for {
			select {
			case <-stopCh:
				return
			case idle := <-idleCh:
				state.mu.Lock()
				changed := state.waylandIdle != idle
				state.waylandIdle = idle
				state.mu.Unlock()
				if changed {
					state.notify()
				}
			case nextSp := <-spotifyCh:
				state.mu.Lock()
				changed := !spotifyEqual(state.spotify, nextSp)
				state.spotify = nextSp
				state.mu.Unlock()
				if changed {
					state.notify()
				}
			case <-lockTicker.C:
				locked := isSwaylocked()
				state.mu.Lock()
				changed := state.locked != locked
				state.locked = locked
				state.mu.Unlock()
				if changed {
					state.notify()
				}
			}
		}
	}()

	go func() {
		for {
			select {
			case <-stopCh:
				return
			default:
			}

			ws, err := dialWS(*endpointFlag, readSecret(*secretFlag, *secretFileFlag))
			if err != nil {
				log.Printf("[lived] connect %s failed: %v (retrying in 5s)", *endpointFlag, err)
				select {
				case <-stopCh:
					return
				case <-time.After(5 * time.Second):
				}
				continue
			}

			log.Printf("[lived] connected to %s", *endpointFlag)
			readErrCh := make(chan error, 1)
			demandCh := make(chan bool, 4)
			go func(c *wsClient) {
				for {
					raw, err := c.ReadMessage()
					if err != nil {
						readErrCh <- err
						return
					}
					if string(raw) == "pong" {
						continue
					}
					var msg IncomingMessage
					if json.Unmarshal(raw, &msg) == nil && msg.Kind == "demand" && msg.Active {
						select {
						case demandCh <- true:
						default:
						}
					}
				}
			}(ws)

			var lastStatus string
			var lastOnline bool
			var lastSpotify *SpotifyData
			hasSent := false

			sendSnap := func(force bool) error {
				snap := state.snapshot()
				if !force && hasSent && snap.Status == lastStatus && snap.Online == lastOnline && spotifyEqual(snap.Spotify, lastSpotify) {
					return nil
				}
				lastStatus, lastOnline, lastSpotify = snap.Status, snap.Online, snap.Spotify
				hasSent = true
				b, err := json.Marshal(snap)
				if err != nil {
					return err
				}
				return ws.WriteText(b)
			}

			// Push immediately on connect so SSR /presence/state never stays stuck on offline.
			connAlive := sendSnap(true) == nil
			pingTicker := time.NewTicker(25 * time.Second)
			for connAlive {
				select {
				case <-stopCh:
					pingTicker.Stop()
					ws.Close()
					return
				case err := <-readErrCh:
					log.Printf("[lived] ws closed: %v", err)
					connAlive = false
				case <-demandCh:
					if sendSnap(true) != nil {
						connAlive = false
					}
				case <-state.changedCh:
					if sendSnap(false) != nil {
						connAlive = false
					}
				case <-pingTicker.C:
					if ws.WriteText([]byte("ping")) != nil {
						connAlive = false
					}
				}
			}

			pingTicker.Stop()
			ws.Close()
			select {
			case <-stopCh:
				return
			case <-time.After(3 * time.Second):
			}
		}
	}()

	<-sigCh
	close(stopCh)
	time.Sleep(100 * time.Millisecond)
}
