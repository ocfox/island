package gen

import (
	"strings"
	"testing"

	"github.com/ocfox/induo/internal/probe"
)

func TestRenderMatchesIslandConventions(t *testing.T) {
	p := &probe.Info{
		Arch:     "x86_64",
		RootDisk: "/dev/vda",
		V4: &probe.NetAddr{
			Dev:     "eth0",
			Family:  "inet",
			Address: "203.0.113.10/24",
			Gateway: "203.0.113.1",
			Dynamic: false,
		},
	}
	def, disko, err := Render(p, Options{
		Name:         "testbox",
		StateVersion: "26.11",
		TCPPorts:     []int{22, 443},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"hosts.testbox",
		"networking.nftables.filter.allowedTCPPorts = [ 22 443 ];",
		`networkConfig.DHCP = "ipv6";`,
		`Gateway = "203.0.113.1"`,
	} {
		if !strings.Contains(def, want) {
			t.Fatalf("default.nix missing %q:\n%s", want, def)
		}
	}
	if !strings.Contains(disko, "flake.modules.nixos.testbox.disko.devices") {
		t.Fatalf("disko.nix missing host name:\n%s", disko)
	}
}
