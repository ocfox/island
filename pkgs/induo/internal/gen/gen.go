// Package gen renders NixOS host and disko module files matching island's conventions.
package gen

import (
	"bytes"
	"embed"
	"fmt"
	"strings"
	"text/template"

	"github.com/ocfox/induo/internal/probe"
)

//go:embed templates/*.tmpl
var templateFS embed.FS

// Options configures host file generation.
type Options struct {
	Name         string
	Disk         string
	StateVersion string
	Minimal      bool
	Keys         []string
	TCPPorts     []int
}

type templateData struct {
	Name         string
	Arch         string
	Disk         string
	StateVersion string
	Keys         []string
	NetworkBlock string
	TCPPorts     string
}

// Render returns the rendered (default.nix, disko.nix) contents.
func Render(p *probe.Info, opts Options) (string, string, error) {
	if opts.Name == "" {
		return "", "", fmt.Errorf("gen: empty host name")
	}
	if opts.Disk == "" {
		opts.Disk = p.RootDisk
	}
	if opts.Disk == "" {
		opts.Disk = "/dev/vda"
	}

	ports := make([]string, 0, len(opts.TCPPorts))
	for _, port := range opts.TCPPorts {
		ports = append(ports, fmt.Sprintf("%d", port))
	}

	data := templateData{
		Name:         opts.Name,
		Arch:         p.Arch,
		Disk:         opts.Disk,
		StateVersion: opts.StateVersion,
		Keys:         opts.Keys,
		NetworkBlock: renderNetwork(p),
		TCPPorts:     strings.Join(ports, " "),
	}

	hostTpl := "templates/default.nix.tmpl"
	if opts.Minimal {
		hostTpl = "templates/minimal.nix.tmpl"
	}

	defaultNix, err := execTemplate(hostTpl, data)
	if err != nil {
		return "", "", err
	}
	diskoNix, err := execTemplate("templates/disko.nix.tmpl", data)
	if err != nil {
		return "", "", err
	}
	return defaultNix, diskoNix, nil
}

func execTemplate(path string, data templateData) (string, error) {
	raw, err := templateFS.ReadFile(path)
	if err != nil {
		return "", err
	}
	tpl, err := template.New(path).Parse(string(raw))
	if err != nil {
		return "", err
	}
	var buf bytes.Buffer
	if err := tpl.Execute(&buf, data); err != nil {
		return "", err
	}
	return buf.String(), nil
}

func renderNetwork(p *probe.Info) string {
	var pinAddrs []string
	var routes []string
	for _, a := range []*probe.NetAddr{p.V4, p.V6} {
		if a == nil {
			continue
		}
		pin := !a.Dynamic || strings.HasSuffix(a.Address, "/128")
		if pin {
			pinAddrs = append(pinAddrs, fmt.Sprintf("%q", a.Address))
			if a.Gateway != "" {
				routes = append(routes, fmt.Sprintf(`            { Gateway = %q; GatewayOnLink = true; }`, a.Gateway))
			}
		}
	}
	if len(pinAddrs) == 0 && len(routes) == 0 {
		return ""
	}

	staticV4 := p.V4 != nil && !p.V4.Dynamic
	staticV6 := p.V6 != nil && !p.V6.Dynamic
	dhcp := "yes"
	switch {
	case staticV4 && staticV6:
		dhcp = "no"
	case staticV4:
		dhcp = "ipv6"
	case staticV6:
		dhcp = "ipv4"
	}

	lines := []string{
		`        systemd.network.networks."10-eth0" = {`,
		fmt.Sprintf(`          networkConfig.DHCP = %q;`, dhcp),
	}
	if len(pinAddrs) > 0 {
		lines = append(lines, fmt.Sprintf("          address = [ %s ];", strings.Join(pinAddrs, " ")))
	}
	if len(routes) > 0 {
		lines = append(lines, "          routes = [")
		lines = append(lines, routes...)
		lines = append(lines, "          ];")
	}
	lines = append(lines, "        };")
	return strings.Join(lines, "\n")
}
