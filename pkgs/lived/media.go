package main

import (
	"context"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"
)

const mprisBusPrefix = "org.mpris.MediaPlayer2."

func queryActiveMedia(conn *dbus.Conn) (*MediaInfo, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()

	var names []string
	if err := conn.BusObject().CallWithContext(ctx, "org.freedesktop.DBus.ListNames", 0).Store(&names); err != nil {
		return nil, err
	}

	for _, name := range names {
		if !strings.HasPrefix(name, mprisBusPrefix) {
			continue
		}
		obj := conn.Object(name, mprisObjectPath)
		var statusVar dbus.Variant
		if err := obj.CallWithContext(ctx, dbusPropsGet, 0, mprisPlayerIface, "PlaybackStatus").Store(&statusVar); err != nil {
			continue
		}
		if strings.TrimSpace(variantString(statusVar)) != "Playing" {
			continue
		}

		var metaVar dbus.Variant
		if err := obj.CallWithContext(ctx, dbusPropsGet, 0, mprisPlayerIface, "Metadata").Store(&metaVar); err != nil {
			continue
		}
		meta := extractMetaMap(metaVar)
		return &MediaInfo{
			PlayerName: strings.TrimPrefix(name, mprisBusPrefix),
			Title:      strings.TrimSpace(variantString(meta["xesam:title"])),
			Artist:     strings.TrimSpace(variantArtist(meta["xesam:artist"])),
			Album:      strings.TrimSpace(variantString(meta["xesam:album"])),
			Playing:    true,
		}, nil
	}
	return nil, nil
}

func mediaEqual(a, b *MediaInfo) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return *a == *b
}

func watchMedia(stopCh <-chan struct{}, ch chan<- *MediaInfo) {
	for {
		select {
		case <-stopCh:
			return
		default:
		}

		conn, err := dbus.ConnectSessionBus()
		if err != nil {
			select {
			case <-stopCh:
				return
			case <-time.After(5 * time.Second):
				continue
			}
		}

		var last *MediaInfo
		check := func() error {
			next, err := queryActiveMedia(conn)
			if err != nil {
				return err
			}
			if !mediaEqual(last, next) {
				last = next
				select {
				case ch <- next:
				default:
				}
			}
			return nil
		}

		if err := check(); err != nil {
			_ = conn.Close()
			time.Sleep(3 * time.Second)
			continue
		}
		ticker := time.NewTicker(3 * time.Second)
	pollLoop:
		for {
			select {
			case <-stopCh:
				ticker.Stop()
				_ = conn.Close()
				return
			case <-ticker.C:
				if err := check(); err != nil {
					break pollLoop
				}
			}
		}
		ticker.Stop()
		_ = conn.Close()
		time.Sleep(3 * time.Second)
	}
}
