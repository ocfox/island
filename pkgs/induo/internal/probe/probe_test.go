package probe

import "testing"

func TestParse(t *testing.T) {
	sample := `
firmware=uefi
arch=x86_64
mem_kib=1024000
rootsrc=/dev/vda2
has_efi=1
has_efibootmgr=1
has_systemd_boot=0
has_bootctl=0
has_grub_reboot=1
efi_mount=/boot/efi
free=/var/tmp:512000
free=/boot:256000
disk=/dev/vda|21474836480|QEMU HARDDISK
mac=eth0|52:54:00:12:34:56
v4=eth0|203.0.113.10/24|203.0.113.1|0
v6=eth0|2001:db8::10/128|fe80::1|0
`
	info, err := Parse(sample)
	if err != nil {
		t.Fatal(err)
	}
	if info.Firmware != "uefi" || info.RootDisk != "/dev/vda" {
		t.Fatalf("unexpected firmware/root: %+v", info)
	}
	if info.V4 == nil || info.V4.MAC != "52:54:00:12:34:56" || info.V4.Dynamic {
		t.Fatalf("unexpected v4: %+v", info.V4)
	}
	if len(info.EFIMounts) != 1 || info.EFIMounts[0] != "/boot/efi" {
		t.Fatalf("unexpected efi mounts: %+v", info.EFIMounts)
	}
}
