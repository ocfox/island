package main

import (
	"encoding/binary"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"time"
)

// Pure-Go Wayland wire protocol client for ext-idle-notify-v1.
const (
	wlObjDisplay      = 1
	wlObjRegistry     = 2
	wlObjSyncCallback = 3
	wlObjSeat         = 4
	wlObjIdleNotifier = 5
	wlObjIdleNoti     = 6
)

func waylandSocketPath() string {
	disp := os.Getenv("WAYLAND_DISPLAY")
	if disp == "" {
		disp = "wayland-1"
	}
	if filepath.IsAbs(disp) {
		return disp
	}
	runtimeDir := os.Getenv("XDG_RUNTIME_DIR")
	if runtimeDir == "" {
		runtimeDir = fmt.Sprintf("/run/user/%d", os.Getuid())
	}
	p := filepath.Join(runtimeDir, disp)
	if _, err := os.Stat(p); err == nil {
		return p
	}
	for _, alt := range []string{"wayland-1", "wayland-0"} {
		candidate := filepath.Join(runtimeDir, alt)
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
	}
	return p
}

func putWaylandString(buf []byte, s string) []byte {
	strLen := uint32(len(s) + 1)
	buf = binary.LittleEndian.AppendUint32(buf, strLen)
	buf = append(buf, s...)
	buf = append(buf, 0)
	for range (4 - (int(strLen) % 4)) % 4 {
		buf = append(buf, 0)
	}
	return buf
}

func sendWaylandMsg(w io.Writer, objID uint32, opcode uint16, payload []byte) error {
	var hdr [8]byte
	binary.LittleEndian.PutUint32(hdr[0:4], objID)
	binary.LittleEndian.PutUint32(hdr[4:8], (uint32(8+len(payload))<<16)|uint32(opcode))
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	if len(payload) > 0 {
		if _, err := w.Write(payload); err != nil {
			return err
		}
	}
	return nil
}

func parseWaylandString(body []byte, off int) (string, int, bool) {
	if off+4 > len(body) {
		return "", off, false
	}
	strLen := int(binary.LittleEndian.Uint32(body[off : off+4]))
	off += 4
	if strLen <= 0 || off+strLen > len(body) {
		return "", off, false
	}
	return string(body[off : off+strLen-1]), off + ((strLen + 3) &^ 3), true
}

func watchWaylandIdle(timeoutMs uint32, idleCh chan<- bool) {
	if timeoutMs == 0 {
		return
	}
	for {
		if err := runWaylandIdleSession(timeoutMs, idleCh); err != nil {
			log.Printf("[lived] wayland-idle ended: %v (retrying in 5s)", err)
		}
		time.Sleep(5 * time.Second)
	}
}

func runWaylandIdleSession(timeoutMs uint32, idleCh chan<- bool) error {
	conn, err := net.Dial("unix", waylandSocketPath())
	if err != nil {
		return err
	}
	defer conn.Close()

	var u32 [4]byte
	binary.LittleEndian.PutUint32(u32[:], wlObjRegistry)
	if err := sendWaylandMsg(conn, wlObjDisplay, 1, u32[:]); err != nil {
		return err
	}
	binary.LittleEndian.PutUint32(u32[:], wlObjSyncCallback)
	if err := sendWaylandMsg(conn, wlObjDisplay, 0, u32[:]); err != nil {
		return err
	}

	var seatName, notifierName uint32
	bound := false
	var hdr [8]byte

	for {
		if _, err := io.ReadFull(conn, hdr[:]); err != nil {
			return err
		}
		objID := binary.LittleEndian.Uint32(hdr[0:4])
		sizeAndOp := binary.LittleEndian.Uint32(hdr[4:8])
		size := int(sizeAndOp >> 16)
		opcode := uint16(sizeAndOp & 0xffff)
		if size < 8 {
			return fmt.Errorf("invalid wayland frame size %d", size)
		}

		var body []byte
		if size > 8 {
			body = make([]byte, size-8)
			if _, err := io.ReadFull(conn, body); err != nil {
				return err
			}
		}

		switch objID {
		case wlObjDisplay:
			if opcode == 0 && len(body) >= 8 {
				msg, _, _ := parseWaylandString(body, 8)
				return fmt.Errorf("wl_display error %d: %s", binary.LittleEndian.Uint32(body[4:8]), msg)
			}
		case wlObjRegistry:
			if opcode == 0 && len(body) >= 8 {
				name := binary.LittleEndian.Uint32(body[0:4])
				iface, next, ok := parseWaylandString(body, 4)
				if !ok || next+4 > len(body) {
					continue
				}
				if iface == "wl_seat" && seatName == 0 {
					seatName = name
				} else if iface == "ext_idle_notifier_v1" && notifierName == 0 {
					notifierName = name
				}
			}
		case wlObjSyncCallback:
			if opcode == 0 && !bound {
				if seatName == 0 || notifierName == 0 {
					return fmt.Errorf("missing globals (wl_seat=%d, ext_idle_notifier_v1=%d)", seatName, notifierName)
				}
				bind := func(name uint32, iface string, newID uint32) error {
					var p []byte
					p = binary.LittleEndian.AppendUint32(p, name)
					p = putWaylandString(p, iface)
					p = binary.LittleEndian.AppendUint32(p, 1)
					p = binary.LittleEndian.AppendUint32(p, newID)
					return sendWaylandMsg(conn, wlObjRegistry, 0, p)
				}
				if err := bind(seatName, "wl_seat", wlObjSeat); err != nil {
					return err
				}
				if err := bind(notifierName, "ext_idle_notifier_v1", wlObjIdleNotifier); err != nil {
					return err
				}
				var req [12]byte
				binary.LittleEndian.PutUint32(req[0:4], wlObjIdleNoti)
				binary.LittleEndian.PutUint32(req[4:8], timeoutMs)
				binary.LittleEndian.PutUint32(req[8:12], wlObjSeat)
				if err := sendWaylandMsg(conn, wlObjIdleNotifier, 1, req[:]); err != nil {
					return err
				}
				bound = true
				log.Printf("[lived] watching ext-idle-notify-v1 (%dms)", timeoutMs)
			}
		case wlObjIdleNoti:
			if opcode == 0 || opcode == 1 {
				idle := opcode == 0
				select {
				case idleCh <- idle:
				default:
				}
			}
		}
	}
}
