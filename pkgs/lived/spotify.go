package main

import (
	"context"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"
)

const (
	spotifyBusName   = "org.mpris.MediaPlayer2.spotify"
	mprisObjectPath  = dbus.ObjectPath("/org/mpris/MediaPlayer2")
	mprisPlayerIface = "org.mpris.MediaPlayer2.Player"
	dbusPropsIface   = "org.freedesktop.DBus.Properties"
	sigNameOwnerChg  = "org.freedesktop.DBus.NameOwnerChanged"
	sigPropsChanged  = "org.freedesktop.DBus.Properties.PropertiesChanged"
	sigMprisSeeked   = "org.mpris.MediaPlayer2.Player.Seeked"
)

type Timestamps struct {
	Start int64 `json:"start"`
	End   int64 `json:"end"`
}

type SpotifyData struct {
	Song        string     `json:"song"`
	Artist      string     `json:"artist"`
	Album       string     `json:"album,omitempty"`
	AlbumArtURL string     `json:"album_art_url"`
	TrackID     string     `json:"track_id"`
	Timestamps  Timestamps `json:"timestamps"`
}

func extractTrackID(raw string) string {
	raw = strings.TrimSpace(raw)
	if i := strings.LastIndex(raw, "/"); i != -1 {
		raw = raw[i+1:]
	}
	if i := strings.LastIndex(raw, ":"); i != -1 {
		raw = raw[i+1:]
	}
	if raw == "notrack" || raw == "ad" {
		return ""
	}
	return raw
}

func normalizeArtURL(u string) string {
	u = strings.TrimSpace(u)
	if rest, ok := strings.CutPrefix(u, "https://open.spotify.com/image/"); ok {
		return "https://i.scdn.co/image/" + rest
	}
	return u
}

func variantString(v dbus.Variant) string {
	switch val := v.Value().(type) {
	case string:
		return val
	case dbus.ObjectPath:
		return string(val)
	default:
		return ""
	}
}

func variantArtist(v dbus.Variant) string {
	switch val := v.Value().(type) {
	case []string:
		return strings.Join(val, ", ")
	case string:
		return val
	default:
		return ""
	}
}

func variantMicros(v dbus.Variant) (int64, bool) {
	switch val := v.Value().(type) {
	case int64:
		return val, true
	case uint64:
		return int64(val), true
	case int32:
		return int64(val), true
	case uint32:
		return int64(val), true
	case float64:
		return int64(val), true
	default:
		return 0, false
	}
}

func extractMeta(v dbus.Variant) map[string]dbus.Variant {
	m, _ := v.Value().(map[string]dbus.Variant)
	return m
}

func buildSpotifyData(status string, meta map[string]dbus.Variant, posUs int64) *SpotifyData {
	if status != "Playing" || len(meta) == 0 {
		return nil
	}
	title := strings.TrimSpace(variantString(meta["xesam:title"]))
	if title == "" {
		return nil
	}
	lengthUs, _ := variantMicros(meta["mpris:length"])
	posMs := max(posUs/1000, 0)
	durMs := max(lengthUs/1000, 0)
	if durMs > 0 && posMs > durMs {
		posMs = 0
	}
	startMs := time.Now().UnixMilli() - posMs
	return &SpotifyData{
		Song:        title,
		Artist:      strings.TrimSpace(variantArtist(meta["xesam:artist"])),
		Album:       strings.TrimSpace(variantString(meta["xesam:album"])),
		AlbumArtURL: normalizeArtURL(variantString(meta["mpris:artUrl"])),
		TrackID:     extractTrackID(variantString(meta["mpris:trackid"])),
		Timestamps:  Timestamps{Start: startMs, End: startMs + durMs},
	}
}

func sameTrack(a, b *SpotifyData) bool {
	if a == nil || b == nil {
		return false
	}
	if a.TrackID != "" && b.TrackID != "" {
		return a.TrackID == b.TrackID
	}
	return a.Song == b.Song && a.Artist == b.Artist
}

func spotifyEqual(a, b *SpotifyData) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.TrackID == b.TrackID &&
		a.Song == b.Song &&
		a.Artist == b.Artist &&
		a.AlbumArtURL == b.AlbumArtURL &&
		a.Timestamps == b.Timestamps
}

func applySeek(cur *SpotifyData, posUs int64) *SpotifyData {
	if cur == nil {
		return nil
	}
	durMs := max(cur.Timestamps.End-cur.Timestamps.Start, 0)
	posMs := max(posUs/1000, 0)
	if durMs > 0 && posMs > durMs {
		posMs = durMs
	}
	startMs := time.Now().UnixMilli() - posMs
	updated := *cur
	updated.Timestamps = Timestamps{Start: startMs, End: startMs + durMs}
	return &updated
}

func getSpotifyOwner(conn *dbus.Conn) string {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	var owner string
	if err := conn.BusObject().CallWithContext(ctx, "org.freedesktop.DBus.GetNameOwner", 0, spotifyBusName).Store(&owner); err != nil {
		return ""
	}
	return owner
}

func syncSpotify(conn *dbus.Conn) (string, map[string]dbus.Variant, int64, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	var props map[string]dbus.Variant
	if err := conn.Object(spotifyBusName, mprisObjectPath).CallWithContext(ctx, "org.freedesktop.DBus.Properties.GetAll", 0, mprisPlayerIface).Store(&props); err != nil {
		return "", nil, 0, false
	}
	posUs, _ := variantMicros(props["Position"])
	return strings.TrimSpace(variantString(props["PlaybackStatus"])), extractMeta(props["Metadata"]), posUs, true
}

func queryPosition(conn *dbus.Conn) int64 {
	ctx, cancel := context.WithTimeout(context.Background(), 800*time.Millisecond)
	defer cancel()
	var v dbus.Variant
	if err := conn.Object(spotifyBusName, mprisObjectPath).CallWithContext(ctx, "org.freedesktop.DBus.Properties.Get", 0, mprisPlayerIface, "Position").Store(&v); err != nil {
		return 0
	}
	posUs, _ := variantMicros(v)
	return posUs
}

func querySpotifyOnce() *SpotifyData {
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return nil
	}
	defer conn.Close()
	s, m, posUs, ok := syncSpotify(conn)
	if !ok {
		return nil
	}
	return buildSpotifyData(s, m, posUs)
}

func watchSpotify(ch chan<- *SpotifyData) {
	for {
		conn, err := dbus.ConnectSessionBus()
		if err != nil {
			time.Sleep(5 * time.Second)
			continue
		}
		_ = conn.AddMatchSignal(dbus.WithMatchObjectPath(mprisObjectPath), dbus.WithMatchInterface(dbusPropsIface), dbus.WithMatchMember("PropertiesChanged"))
		_ = conn.AddMatchSignal(dbus.WithMatchObjectPath(mprisObjectPath), dbus.WithMatchInterface(mprisPlayerIface), dbus.WithMatchMember("Seeked"))
		_ = conn.AddMatchSignal(dbus.WithMatchSender("org.freedesktop.DBus"), dbus.WithMatchInterface("org.freedesktop.DBus"), dbus.WithMatchMember("NameOwnerChanged"), dbus.WithMatchArg(0, spotifyBusName))

		sigCh := make(chan *dbus.Signal, 32)
		conn.Signal(sigCh)

		owner := getSpotifyOwner(conn)
		var status string
		var meta map[string]dbus.Variant
		var last *SpotifyData

		refresh := func() {
			if s, m, posUs, ok := syncSpotify(conn); ok {
				status, meta = s, m
				last = buildSpotifyData(s, m, posUs)
				ch <- last
			}
		}
		if owner != "" {
			refresh()
		}

		for sig := range sigCh {
			if sig == nil {
				break
			}
			switch sig.Name {
			case sigNameOwnerChg:
				if len(sig.Body) < 3 {
					continue
				}
				name, _ := sig.Body[0].(string)
				newOwner, _ := sig.Body[2].(string)
				if name != spotifyBusName {
					continue
				}
				owner = newOwner
				if owner == "" {
					status, meta = "", nil
					if last != nil {
						last = nil
						ch <- nil
					}
				} else {
					refresh()
				}
			case sigMprisSeeked:
				if owner == "" || sig.Sender != owner || len(sig.Body) < 1 {
					continue
				}
				posUs, ok := variantMicros(dbus.MakeVariant(sig.Body[0]))
				if !ok {
					continue
				}
				if last != nil {
					last = applySeek(last, posUs)
					ch <- last
				} else if status == "Playing" && len(meta) > 0 {
					last = buildSpotifyData(status, meta, posUs)
					ch <- last
				}
			case sigPropsChanged:
				if owner == "" || sig.Sender != owner || len(sig.Body) < 2 {
					continue
				}
				if iface, _ := sig.Body[0].(string); iface != mprisPlayerIface {
					continue
				}
				changed, ok := sig.Body[1].(map[string]dbus.Variant)
				if !ok {
					continue
				}
				if status == "" && len(meta) == 0 {
					refresh()
					continue
				}
				if v, ok := changed["PlaybackStatus"]; ok {
					status = strings.TrimSpace(variantString(v))
				}
				if v, ok := changed["Metadata"]; ok {
					if m := extractMeta(v); m != nil {
						meta = m
					}
				}
				if status != "Playing" {
					if last != nil {
						last = nil
						ch <- nil
					}
					continue
				}
				if len(meta) == 0 {
					refresh()
					continue
				}
				probe := buildSpotifyData(status, meta, 0)
				if probe == nil {
					if last != nil {
						last = nil
						ch <- nil
					}
					continue
				}
				if last != nil && sameTrack(last, probe) {
					probe.Timestamps = last.Timestamps
					if v, ok := changed["Position"]; ok {
						if posUs, ok := variantMicros(v); ok {
							expectedMs := time.Now().UnixMilli() - last.Timestamps.Start
							diff := posUs/1000 - expectedMs
							if diff > 1500 || diff < -1500 {
								probe = applySeek(probe, posUs)
							}
						}
					}
					last = probe
					ch <- last
					continue
				}
				var posUs int64
				if last == nil {
					if v, ok := changed["Position"]; ok {
						posUs, _ = variantMicros(v)
					} else {
						posUs = queryPosition(conn)
					}
				}
				last = buildSpotifyData(status, meta, posUs)
				ch <- last
			}
		}

		_ = conn.Close()
		ch <- nil
		time.Sleep(3 * time.Second)
	}
}
