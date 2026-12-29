// Package probe inspects a remote Linux host via a minimal POSIX shell script
// emitting line-oriented key=value records (never hand-concatenated JSON) and
// parses them into a strongly-typed Info struct.
package probe

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/ocfox/induo/internal/protocol"
)

// NetAddr represents a single routable address discovered on the remote host.
type NetAddr struct {
	Dev     string `json:"dev"`
	MAC     string `json:"mac"`
	Family  string `json:"family"` // "inet" or "inet6"
	Address string `json:"address"`
	Gateway string `json:"gateway,omitempty"`
	Dynamic bool   `json:"dynamic"`
}

// Info captures hardware, firmware, storage, network, and bootloader facts.
type Info struct {
	Firmware    string          `json:"firmware"` // "uefi" or "bios"
	Arch        string          `json:"arch"`
	MemTotalKiB int64           `json:"mem_total_kib"`
	RootSource  string          `json:"root_source"`
	RootDisk    string          `json:"root_disk"`
	Disks       []protocol.Disk `json:"disks"`
	V4          *NetAddr        `json:"v4,omitempty"`
	V6          *NetAddr        `json:"v6,omitempty"`
	HasEFI      bool            `json:"has_efi"`
	EFIMounts   []string        `json:"efi_mounts"`
	HasBootmgr  bool            `json:"has_efibootmgr"`
	HasSystemd  bool            `json:"has_systemd_boot"`
	HasBootctl  bool            `json:"has_bootctl"`
	HasGrub     bool            `json:"has_grub_reboot"`
	LimineConf  string          `json:"limine_conf,omitempty"`
	FreeKiB     map[string]int64 `json:"free_kib"`
}

// Script is a portable POSIX sh probe runnable on Alpine/Debian/Ubuntu/Arch/NixOS.
// It outputs safe key=value lines so unusual device or interface names can never corrupt JSON.
const Script = `set -u
echo "firmware=$( [ -d /sys/firmware/efi ] && echo uefi || echo bios )"
echo "arch=$(uname -m)"
echo "mem_kib=$(awk '/MemTotal/{print $2; exit}' /proc/meminfo 2>/dev/null || echo 0)"
echo "rootsrc=$(findmnt -n -o SOURCE / 2>/dev/null || awk '$2=="/"{print $1; exit}' /proc/mounts)"
echo "has_efi=$( [ -d /sys/firmware/efi ] && echo 1 || echo 0 )"
echo "has_efibootmgr=$( command -v efibootmgr >/dev/null 2>&1 && echo 1 || echo 0 )"
echo "has_bootctl=$( command -v bootctl >/dev/null 2>&1 && echo 1 || echo 0 )"
echo "has_grub_reboot=$( (command -v grub2-reboot >/dev/null 2>&1 || command -v grub-reboot >/dev/null 2>&1) && echo 1 || echo 0 )"

for d in $(findmnt -t fat,vfat -n -o TARGET 2>/dev/null) /efi /boot/efi /boot/EFI /boot; do
  [ -d "$d" ] || continue
  [ -d "$d/loader/entries" ] && echo "has_systemd_boot=1"
  if mountpoint -q "$d" 2>/dev/null && df -T "$d" 2>/dev/null | awk 'NR==2{exit !($2 ~ /fat/)}'; then
    echo "efi_mount=$d"
  fi
done

for l in /boot/limine/limine.conf /boot/limine.conf /boot/limine.cfg /boot/EFI/limine/limine.conf /efi/limine/limine.conf /efi/limine.conf /limine.conf; do
  [ -f "$l" ] && echo "limine_conf=$l" && break
done

for p in /var/tmp /boot / /efi /boot/efi; do
  [ -d "$p" ] || continue
  kb=$(df -k "$p" 2>/dev/null | awk 'NR==2{print $4}')
  [ -n "${kb:-}" ] && echo "free=$p:$kb"
done

for d in /sys/block/*; do
  n=$(basename "$d")
  case "$n" in loop*|ram*|zram*|sr*|dm-*) continue ;; esac
  sz=$(cat "$d/size" 2>/dev/null || echo 0)
  [ "$sz" -gt 0 ] 2>/dev/null || continue
  model=$(tr -d '\r\n' < "$d/device/model" 2>/dev/null || true)
  echo "disk=/dev/$n|$((sz * 512))|$model"
done

for d in /sys/class/net/*; do
  [ -d "$d" ] || continue
  n=$(basename "$d")
  [ "$n" = "lo" ] && continue
  mac=$(cat "$d/address" 2>/dev/null || true)
  echo "mac=$n|$mac"
done

if command -v ip >/dev/null 2>&1; then
  dev4=$(ip route get 1.1.1.1 2>/dev/null | awk '{for(i=1;i<=NF;i++) if($i=="dev"){print $(i+1); exit}}' || true)
  if [ -n "${dev4:-}" ]; then
    gw4=$(ip route show default dev "$dev4" 2>/dev/null | awk '{for(i=1;i<=NF;i++) if($i=="via"){print $(i+1); exit}}' || true)
    line4=$(ip -4 -o addr show dev "$dev4" scope global 2>/dev/null | head -n1 || true)
    addr4=$(printf '%s\n' "$line4" | awk '{print $4}')
    dyn4=$(printf '%s\n' "$line4" | grep -q ' dynamic ' && echo 1 || echo 0)
    [ -n "${addr4:-}" ] && echo "v4=$dev4|$addr4|${gw4:-}|$dyn4"
  fi
  dev6=$(ip -6 route get 2606:4700:4700::1111 2>/dev/null | awk '{for(i=1;i<=NF;i++) if($i=="dev"){print $(i+1); exit}}' || true)
  if [ -n "${dev6:-}" ]; then
    gw6=$(ip -6 route show default dev "$dev6" 2>/dev/null | awk '{for(i=1;i<=NF;i++) if($i=="via"){print $(i+1); exit}}' || true)
    line6=$(ip -6 -o addr show dev "$dev6" scope global 2>/dev/null | head -n1 || true)
    addr6=$(printf '%s\n' "$line6" | awk '{print $4}')
    dyn6=$(printf '%s\n' "$line6" | grep -q ' dynamic ' && echo 1 || echo 0)
    [ -n "${addr6:-}" ] && echo "v6=$dev6|$addr6|${gw6:-}|$dyn6"
  fi
fi
`

// Parse converts the output of Script into a structured Info value.
func Parse(raw string) (*Info, error) {
	info := &Info{
		Firmware: "bios",
		Arch:     "x86_64",
		FreeKiB:  make(map[string]int64),
	}
	macs := make(map[string]string)
	seenEFI := make(map[string]bool)

	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		switch key {
		case "firmware":
			info.Firmware = val
		case "arch":
			info.Arch = val
		case "mem_kib":
			info.MemTotalKiB, _ = strconv.ParseInt(val, 10, 64)
		case "rootsrc":
			info.RootSource = val
		case "has_efi":
			info.HasEFI = val == "1"
		case "has_efibootmgr":
			info.HasBootmgr = val == "1"
		case "has_systemd_boot":
			info.HasSystemd = val == "1"
		case "has_bootctl":
			info.HasBootctl = val == "1"
		case "has_grub_reboot":
			info.HasGrub = val == "1"
		case "limine_conf":
			info.LimineConf = val
		case "efi_mount":
			clean := filepath.Clean(val)
			if !seenEFI[clean] {
				seenEFI[clean] = true
				info.EFIMounts = append(info.EFIMounts, clean)
			}
		case "free":
			if p, kbStr, ok := strings.Cut(val, ":"); ok {
				if kb, err := strconv.ParseInt(kbStr, 10, 64); err == nil {
					info.FreeKiB[filepath.Clean(p)] = kb
				}
			}
		case "disk":
			parts := strings.SplitN(val, "|", 3)
			if len(parts) >= 2 {
				sz, err := strconv.ParseInt(parts[1], 10, 64)
				if err != nil {
					continue
				}
				model := ""
				if len(parts) == 3 {
					model = strings.TrimSpace(parts[2])
				}
				info.Disks = append(info.Disks, protocol.Disk{
					Path:      parts[0],
					SizeBytes: sz,
					Model:     model,
				})
			}
		case "mac":
			if dev, mac, ok := strings.Cut(val, "|"); ok {
				macs[dev] = mac
			}
		case "v4":
			if na := parseAddr("inet", val, macs); na != nil {
				info.V4 = na
			}
		case "v6":
			if na := parseAddr("inet6", val, macs); na != nil {
				info.V6 = na
			}
		}
	}

	// Fill MACs if net lines appeared before mac lines.
	if info.V4 != nil && info.V4.MAC == "" {
		info.V4.MAC = macs[info.V4.Dev]
	}
	if info.V6 != nil && info.V6.MAC == "" {
		info.V6.MAC = macs[info.V6.Dev]
	}

	// Identify root disk by prefix match against rootsrc.
	for i := range info.Disks {
		if info.RootSource != "" && strings.HasPrefix(info.RootSource, info.Disks[i].Path) {
			info.Disks[i].IsRoot = true
			info.RootDisk = info.Disks[i].Path
			break
		}
	}
	if info.RootDisk == "" && len(info.Disks) > 0 {
		info.RootDisk = info.Disks[0].Path
	}
	if info.Arch == "" {
		return nil, fmt.Errorf("probe: missing arch field")
	}
	return info, nil
}

func parseAddr(family, val string, macs map[string]string) *NetAddr {
	parts := strings.SplitN(val, "|", 4)
	if len(parts) != 4 || parts[1] == "" {
		return nil
	}
	return &NetAddr{
		Dev:     parts[0],
		MAC:     macs[parts[0]],
		Family:  family,
		Address: parts[1],
		Gateway: parts[2],
		Dynamic: parts[3] == "1",
	}
}

// NetConfig builds the protocol.NetConfig payload injected into the RAM stage.
func (i *Info) NetConfig() protocol.NetConfig {
	var cfg protocol.NetConfig
	for _, a := range []*NetAddr{i.V4, i.V6} {
		if a == nil {
			continue
		}
		cfg.Interfaces = append(cfg.Interfaces, protocol.NetInterface{
			MAC:     a.MAC,
			Address: a.Address,
			Gateway: a.Gateway,
			Family:  a.Family,
			Dynamic: a.Dynamic,
		})
	}
	return cfg
}
