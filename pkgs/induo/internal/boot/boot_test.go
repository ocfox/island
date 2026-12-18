package boot

import (
	"strings"
	"testing"

	"github.com/ocfox/induo/internal/probe"
)

func TestSelectPriority(t *testing.T) {
	p := &probe.Info{
		HasEFI:     true,
		HasBootmgr: true,
		HasGrub:    true,
		EFIMounts:  []string{"/boot/efi"},
		LimineConf: "/boot/limine.conf",
	}
	s, err := Select(p)
	if err != nil {
		t.Fatal(err)
	}
	if s.Name != "efibootmgr" {
		t.Fatalf("expected efibootmgr, got %s", s.Name)
	}

	p.HasEFI = false
	p.HasGrub = false
	s, err = Select(p)
	if err != nil {
		t.Fatal(err)
	}
	if s.Name != "limine" {
		t.Fatalf("expected limine, got %s", s.Name)
	}
	script := s.InstallScript("/var/tmp/induo", 180)
	if !strings.Contains(script, LimineBeginMarker) || !strings.Contains(script, LimineEndMarker) {
		t.Fatalf("limine script missing idempotent markers:\n%s", script)
	}
}
