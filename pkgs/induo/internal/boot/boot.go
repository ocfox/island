// Package boot selects and renders a single, idempotent bootloader strategy
// to boot the RAM stage without relying on kexec (essential for small-RAM hosts).
package boot

import (
	"fmt"
	"strings"

	"github.com/ocfox/induo/internal/probe"
)

const (
	// LimineBeginMarker / LimineEndMarker bracket the idempotent induo entry block.
	LimineBeginMarker = "# induo:begin"
	LimineEndMarker   = "# induo:end"
)

// Strategy describes a single concrete next-boot strategy.
type Strategy struct {
	Name      string
	NeedsGrub bool
	EFIMount  string
	LimineCfg string
	Summary   string
}

// Select chooses the single cleanest bootloader strategy from probe facts.
// Order:
//  1. UEFI BootNext via efibootmgr (direct grub.efi chainload on ESP)
//  2. systemd-boot Type #2 BLS entry via bootctl set-oneshot
//  3. GRUB (grub2-reboot / grub-reboot)
//  4. Limine (idempotent marker-delimited entry)
func Select(p *probe.Info) (Strategy, error) {
	efiMount := ""
	if len(p.EFIMounts) > 0 {
		efiMount = p.EFIMounts[0]
	}

	if p.HasEFI && p.HasBootmgr && efiMount != "" {
		return Strategy{
			Name:      "efibootmgr",
			NeedsGrub: true,
			EFIMount:  efiMount,
			Summary:   fmt.Sprintf("UEFI BootNext via %s/EFI/induo/grub.efi", efiMount),
		}, nil
	}

	if p.HasSystemd && efiMount != "" {
		return Strategy{
			Name:      "systemd-boot",
			NeedsGrub: true,
			EFIMount:  efiMount,
			Summary:   fmt.Sprintf("systemd-boot oneshot entry %s/loader/entries/induo.conf", efiMount),
		}, nil
	}

	if p.HasGrub {
		return Strategy{
			Name:    "grub",
			Summary: "GRUB oneshot reboot (menuentry \"induo-stage\")",
		}, nil
	}

	if p.LimineConf != "" {
		return Strategy{
			Name:      "limine",
			LimineCfg: p.LimineConf,
			Summary:   fmt.Sprintf("Limine idempotent entry in %s", p.LimineConf),
		}, nil
	}

	return Strategy{}, fmt.Errorf("no supported bootloader detected (checked efibootmgr, systemd-boot, grub, limine)")
}

// InstallScript builds the minimal POSIX sh script for the chosen strategy.
// Unlike the old shotgun approach, only the single selected strategy runs and
// errors fail immediately rather than being swallowed.
func (s Strategy) InstallScript(remoteDir string, timeoutSec int) string {
	cmdline := fmt.Sprintf(
		"console=tty0 console=ttyS0,115200n8 console=ttyAMA0,115200n8 panic=10 net.ifnames=0 random.trust_cpu=on induo.timeout=%d",
		timeoutSec,
	)

	var b strings.Builder
	b.WriteString("set -eu\n")
	fmt.Fprintf(&b, "mkdir -p /boot/induo\n")
	fmt.Fprintf(&b, "cp -f %s/kernel /boot/induo/kernel\n", remoteDir)
	fmt.Fprintf(&b, "cp -f %s/initrd /boot/induo/initrd\n", remoteDir)

	switch s.Name {
	case "efibootmgr":
		fmt.Fprintf(&b, `mkdir -p %[1]s/EFI/induo
cp -f %[2]s/grub.efi %[1]s/EFI/induo/grub.efi
part=$(findmnt -n -o SOURCE %[1]s)
disk=$(lsblk -rn --inverse "$part" | awk '$6=="disk"{print $1; exit}')
[ -n "$disk" ] || disk=$(printf '%%s\n' "$part" | sed -E 's|^/dev/||; s|p?[0-9]+$||')
pnum=$(cat "/sys/class/block/$(basename "$part")/partition")
for id in $(efibootmgr | awk '/induo/{print $1}' | tr -d 'Boot*'); do
  efibootmgr -B -b "$id" >/dev/null
done
efibootmgr --create-only -d "/dev/$disk" -p "$pnum" -L "induo" -l '\EFI\induo\grub.efi' >/dev/null
id=$(efibootmgr | awk '/induo/{print $1}' | tr -d 'Boot*' | head -n1)
[ -n "$id" ]
efibootmgr -n "$id" >/dev/null
echo "OK:efibootmgr"
`, s.EFIMount, remoteDir)

	case "systemd-boot":
		fmt.Fprintf(&b, `mkdir -p %[1]s/EFI/induo %[1]s/loader/entries
cp -f %[2]s/grub.efi %[1]s/EFI/induo/grub.efi
cat > %[1]s/loader/entries/induo.conf << 'EOF'
title induo-stage
efi /EFI/induo/grub.efi
EOF
if command -v bootctl >/dev/null 2>&1; then
  bootctl set-oneshot induo.conf
else
  sed -i 's/^default .*/default induo.conf/' %[1]s/loader/loader.conf
fi
echo "OK:systemd-boot"
`, s.EFIMount, remoteDir)

	case "grub":
		fmt.Fprintf(&b, `entry=$(cat << 'EOF'
menuentry "induo-stage" {
  search --no-floppy --file --set=root /boot/induo/kernel
  linux ($root)/boot/induo/kernel %s
  initrd ($root)/boot/induo/initrd
}
EOF
)
if [ -d /boot/grub2 ]; then
  printf '%%s\n' "$entry" > /boot/grub2/custom.cfg
  grub2-reboot "induo-stage"
elif [ -d /boot/grub ]; then
  printf '%%s\n' "$entry" > /boot/grub/custom.cfg
  grub-reboot "induo-stage"
else
  echo "grub directory not found" >&2
  exit 1
fi
echo "OK:grub"
`, cmdline)

	case "limine":
		fmt.Fprintf(&b, `conf=%[1]s
bak="${conf}.induo-bak"
[ -f "$bak" ] || cp -f "$conf" "$bak"
# Detect whether /boot is a separate mountpoint so boot():/ points to the right root.
if mountpoint -q /boot 2>/dev/null; then
  kpath="boot():/induo/kernel"
  ipath="boot():/induo/initrd"
else
  kpath="boot():/boot/induo/kernel"
  ipath="boot():/boot/induo/initrd"
fi
tmp=$(mktemp)
trap 'rm -f "$tmp" "$tmp.orig"' EXIT
awk '/^%[2]s$/{skip=1; next} /^%[3]s$/{skip=0; next} !skip' "$bak" > "$tmp.orig"
{
  printf '%%s\n' '%[2]s'
  printf 'default_entry: 1\n'
  printf '%%s\n' '%[3]s'
  awk '!/^default_entry:/' "$tmp.orig" | awk -v beg='%[2]s' -v end='%[3]s' -v kp="$kpath" -v ip="$ipath" -v cl='%[4]s' '
    !inserted && /^(\/|\+|[#] NixOS boot entries)/ {
      print beg
      print "/induo-stage"
      print "protocol: linux"
      print "kernel_path: " kp
      print "cmdline: " cl
      print "module_path: " ip
      print end
      print ""
      inserted=1
    }
    { print }
    END {
      if (!inserted) {
        print beg
        print "/induo-stage"
        print "protocol: linux"
        print "kernel_path: " kp
        print "cmdline: " cl
        print "module_path: " ip
        print end
      }
    }
  '
} > "$tmp"
mv "$tmp" "$conf"
echo "OK:limine"
`, s.LimineCfg, LimineBeginMarker, LimineEndMarker, cmdline)
	}

	return b.String()
}
