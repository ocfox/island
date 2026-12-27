package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

func getEnv(key, fallback string) string {
	if val := os.Getenv(key); val != "" {
		return val
	}
	return fallback
}

func defaultAgentID() string {
	if id := os.Getenv("LIVED_AGENT_ID"); id != "" {
		return id
	}
	if host, err := os.Hostname(); err == nil && host != "" {
		return host
	}
	return "localhost"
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
		data, err := os.ReadFile(file)
		if err == nil {
			return strings.TrimSpace(string(data))
		}
		log.Printf("warning: failed to read secret file %s: %v", file, err)
	}
	return os.Getenv("LIVED_SECRET")
}

func buildSnapshot(waylandIdle bool, spotify *SpotifyData, sway SwaySnapshot, locked bool) PresencePayload {
	status := "online"
	if waylandIdle || !sway.ScreenOn || locked {
		status = "idle"
	}
	// If actively listening to Spotify while screen is on and unlocked, keep online = true
	online := status == "online" || (spotify != nil && sway.ScreenOn && !locked)

	desktop := &DesktopState{
		Workspace: sway.Workspace,
		Activity:  sway.Activity,
		App:       sway.App,
		ScreenOn:  sway.ScreenOn,
	}

	return PresencePayload{
		Kind:      "state",
		Status:    status,
		Online:    online,
		Spotify:   spotify,
		Desktop:   desktop,
		UpdatedAt: time.Now().UnixMilli(),
	}
}

func ensureSessionEnv() {
	runtimeDir := os.Getenv("XDG_RUNTIME_DIR")
	if runtimeDir == "" {
		runtimeDir = fmt.Sprintf("/run/user/%d", os.Getuid())
		_ = os.Setenv("XDG_RUNTIME_DIR", runtimeDir)
	}
	if os.Getenv("DBUS_SESSION_BUS_ADDRESS") == "" {
		busPath := runtimeDir + "/bus"
		if _, err := os.Stat(busPath); err == nil {
			_ = os.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path="+busPath)
		}
	}
}

type presenceState struct {
	mu           sync.Mutex
	waylandIdle  bool
	spotify      *SpotifyData
	sway         SwaySnapshot
	locked       bool
	changedCh    chan bool // true = force send (e.g. spotify change)
}

func newPresenceState(initialSpotify *SpotifyData, initialSway SwaySnapshot, initialLocked bool) *presenceState {
	return &presenceState{
		spotify:   initialSpotify,
		sway:      initialSway,
		locked:    initialLocked,
		changedCh: make(chan bool, 4),
	}
}

func (p *presenceState) notify(force bool) {
	select {
	case p.changedCh <- force:
	default:
		if force {
			select {
			case <-p.changedCh:
			default:
			}
			select {
			case p.changedCh <- true:
			default:
			}
		}
	}
}

func (p *presenceState) snapshot() PresencePayload {
	p.mu.Lock()
	idle := p.waylandIdle
	sp := p.spotify
	sway := p.sway
	locked := p.locked
	p.mu.Unlock()
	return buildSnapshot(idle, sp, sway, locked)
}

func main() {
	ensureSessionEnv()
	endpointFlag := flag.String("endpoint", getEnv("LIVED_ENDPOINT", "wss://live.s4r.in/presence/push"), "WebSocket push endpoint")
	secretFlag := flag.String("secret", "", "Bearer secret for authentication")
	secretFileFlag := flag.String("secret-file", "", "Path to file containing Bearer secret")
	idleFlag := flag.Int("idle-timeout", 300, "Idle timeout in seconds before marking presence status as idle")
	activityIdleMsFlag := flag.Int("activity-idle-ms", 30000, "Activity idle timeout in milliseconds for local metrics (0 disables)")
	metricsAddrFlag := flag.String("metrics-addr", getEnv("LIVED_METRICS_ADDR", ""), "HTTP address to serve /health, /current, /metrics (empty disables)")
	agentIDFlag := flag.String("agent-id", defaultAgentID(), "agent_id label for Prometheus metrics")
	printFlag := flag.Bool("print", false, "Collect current snapshot once, print JSON to stdout and exit")
	flag.Parse()

	if envIdle := os.Getenv("LIVED_IDLE_SECONDS"); envIdle != "" {
		if iv, err := strconv.Atoi(envIdle); err == nil && iv > 0 {
			*idleFlag = iv
		}
	}
	if envActIdle := os.Getenv("LIVED_ACTIVITY_IDLE_MS"); envActIdle != "" {
		if iv, err := strconv.Atoi(envActIdle); err == nil && iv >= 0 {
			*activityIdleMsFlag = iv
		}
	}
	if *idleFlag <= 0 {
		*idleFlag = 300
	}
	if *activityIdleMsFlag < 0 {
		*activityIdleMsFlag = 0
	}

	if *printFlag {
		sp := querySpotifyOnce()
		sway, _ := querySwaySnapshot()
		snap := buildSnapshot(false, sp, sway, isSwaylocked())
		data, _ := json.MarshalIndent(snap, "", "  ")
		fmt.Println(string(data))
		return
	}

	metricsEnabled := *metricsAddrFlag != ""

	stopCh := make(chan struct{})
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)

	initialSway, _ := querySwaySnapshot()
	initialLocked := isSwaylocked()
	initialSpotify := querySpotifyOnce()

	state := newPresenceState(initialSpotify, initialSway, initialLocked)

	var tracker *ActivityTracker
	var activityIdleMs uint32
	if metricsEnabled {
		tracker = NewActivityTracker(*agentIDFlag)
		tracker.ObserveFocus(initialSway.RawAppID, initialSway.RawTitle, initialSway.RawWorkspace, initialSway.ScreenOn, initialLocked)
		tracker.StartHeartbeat(stopCh)
		activityIdleMs = uint32(*activityIdleMsFlag)
		go runMetricsServer(*metricsAddrFlag, tracker, stopCh)
	}

	presenceIdleCh := make(chan bool, 4)
	activityIdleCh := make(chan bool, 4)
	swayCh := make(chan struct{}, 4)
	spotifyCh := make(chan *SpotifyData, 8)
	mediaCh := make(chan *MediaInfo, 8)

	go watchWaylandIdle(uint32(*idleFlag)*1000, activityIdleMs, presenceIdleCh, activityIdleCh)
	go watchSwayEvents(swayCh)
	go watchSpotify(spotifyCh)
	if metricsEnabled {
		go watchMedia(stopCh, mediaCh)
	}

	// Independent local state & activity collector: never blocked by WS disconnects or visitor demand.
	go func() {
		lockTicker := time.NewTicker(5 * time.Second)
		defer lockTicker.Stop()

		refreshSway := func() {
			sway, _ := querySwaySnapshot()
			locked := isSwaylocked()
			state.mu.Lock()
			state.sway = sway
			state.locked = locked
			state.mu.Unlock()
			if tracker != nil {
				tracker.ObserveFocus(sway.RawAppID, sway.RawTitle, sway.RawWorkspace, sway.ScreenOn, locked)
			}
			state.notify(false)
		}

		for {
			select {
			case <-stopCh:
				return
			case idle := <-presenceIdleCh:
				state.mu.Lock()
				state.waylandIdle = idle
				state.mu.Unlock()
				state.notify(false)
			case idle := <-activityIdleCh:
				if tracker != nil {
					tracker.ObserveIdle(idle)
				}
			case nextSp := <-spotifyCh:
				state.mu.Lock()
				changed := !spotifyEqual(state.spotify, nextSp)
				if changed {
					state.spotify = nextSp
				}
				state.mu.Unlock()
				if changed {
					state.notify(true)
				}
			case media := <-mediaCh:
				if tracker != nil {
					tracker.ObserveMedia(media)
				}
			case <-swayCh:
				time.Sleep(60 * time.Millisecond)
			drainSway:
				for {
					select {
					case <-swayCh:
					default:
						break drainSway
					}
				}
				refreshSway()
			case <-lockTicker.C:
				locked := isSwaylocked()
				state.mu.Lock()
				lockChanged := state.locked != locked
				state.locked = locked
				sway := state.sway
				state.mu.Unlock()
				if lockChanged {
					if tracker != nil {
						tracker.ObserveFocus(sway.RawAppID, sway.RawTitle, sway.RawWorkspace, sway.ScreenOn, locked)
					}
					state.notify(false)
				}
			}
		}
	}()

	// Independent WebSocket presence pusher.
	go func() {
		for {
			select {
			case <-stopCh:
				return
			default:
			}

			secret := readSecret(*secretFlag, *secretFileFlag)
			ws, err := dialWS(*endpointFlag, secret)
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
			pokeCh := make(chan struct{}, 1)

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
					if json.Unmarshal(raw, &msg) == nil {
						switch msg.Kind {
						case "demand":
							select {
							case demandCh <- msg.Active:
							default:
							}
						case "poke":
							select {
							case pokeCh <- struct{}{}:
							default:
							}
						}
					}
				}
			}(ws)

			var lastDesktop DesktopState
			var lastStatus string
			var lastOnline bool
			visitorsActive := false

			sendSnap := func(force bool) error {
				if !visitorsActive {
					return nil
				}
				snap := state.snapshot()
				if !force && snap.Desktop != nil &&
					*snap.Desktop == lastDesktop &&
					snap.Status == lastStatus &&
					snap.Online == lastOnline {
					return nil
				}
				if snap.Desktop != nil {
					lastDesktop = *snap.Desktop
				}
				lastStatus = snap.Status
				lastOnline = snap.Online

				b, err := json.Marshal(snap)
				if err != nil {
					return err
				}
				return ws.WriteText(b)
			}

			pingTicker := time.NewTicker(25 * time.Second)

			connAlive := true
			for connAlive {
				select {
				case <-stopCh:
					pingTicker.Stop()
					ws.Close()
					return
				case err := <-readErrCh:
					log.Printf("[lived] ws closed: %v", err)
					connAlive = false
				case active := <-demandCh:
					visitorsActive = active
					if visitorsActive {
						if err := sendSnap(true); err != nil {
							connAlive = false
						}
					}
				case <-pokeCh:
					snap := state.snapshot()
					if snap.Online && snap.Desktop != nil && snap.Desktop.ScreenOn {
						go notifyPoke()
					}
				case force := <-state.changedCh:
					if err := sendSnap(force); err != nil {
						connAlive = false
					}
				case <-pingTicker.C:
					if err := ws.WriteText([]byte("ping")); err != nil {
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
	log.Printf("[lived] shutting down...")
	close(stopCh)
	time.Sleep(100 * time.Millisecond)
}
