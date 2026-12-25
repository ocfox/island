# island

Personal NixOS flake managing desktop and VPS hosts (`flake-parts` + `import-tree` dendritic layout).

## Structure

- `flake.nix`: Minimal entry; `import-tree ./modules` auto-loads every `.nix` file under `modules/` (ignoring `_`-prefixed helper files).
- `modules/flake-parts/`: Core flake wiring (`topology.nix`, `nixos.nix`, `flake-parts.nix`, `kix.nix`, `systems.nix`, `devshell.nix`).
  - `topology.nix` defines `options.island` (`acmeEmail`, `domains`, `tailscale`, `wireguard.kumoExit`, `cloudKernelModules`) as the single source of truth.
- `modules/core/`: Minimal core shared across managed hosts (`core.nix`, `boot.nix`, `disko.nix`, `nftables.nix`, `nix.nix`, `ssh.nix`, `users.nix`, `dotfiles.nix`, `networkd.nix`).
- `modules/roles/`: Purely additive composable roles (`workstation.nix`, `vps.nix`, `minimal.nix`, `tailscale.nix`, `shell.nix`).
- `modules/desktop/`: Hardware-independent desktop modules (`sway.nix`, `waybar/`, `audio.nix`, `fonts.nix`, `foot.nix`, `gtk.nix`, `helix.nix`, `i18n.nix`, `mako.nix`, `mpv.nix`, `steam.nix`, `xdg.nix`, `fetch.nix`).
- `modules/services/`: Service modules including shared `ingress.nix` (`my.ingress`: Caddy + Cloudflare DNS-01 ACME with wildcard certs and `acme` group) and `concord.nix` TPROXY.
- `modules/hosts/`: Host definitions registered strictly via `hosts.<name> = { system; stateVersion; useCore ? true; module = ...; };`. Host-private splits use `_`-prefixed files (`_displays.nix`, `_backup.nix`) imported explicitly.
- `pkgs/`: Custom derivations auto-loaded as `pkgs.local.<name>` via `self.overlays.default`. External versions/hashes live in `pkgs/sources.json`, updated by `./pkgs/update.py`.
- `secrets/`: `kix` v2 age-encrypted secrets (`*.age`), served via `kix.socket` (`LoadCredential=`) or materialized to `/run/kix/files/<name>` on noswap tmpfs when `materialize = true`.

## Commands

- `just check`: Run `nix flake check` (includes `hosts-eval` covering all 9 hosts on `x86_64-linux`).
- `just test [host]` / `just switch [host]`: Run `nixos-rebuild test|switch` (local host when `host` is omitted; `--target-host <host> --sudo` when provided).
- `just status` / `just edit <id|file>` / `just seal`: Inspect, edit, or re-seal `kix` secrets (requires YubiKey).
- `just update [pkg]`: Update `pkgs/sources.json` via `./pkgs/update.py`.
- `just iso`: Build the portable `mini` Nix To-Go live ISO (`nix build .#mini-iso`).

## Hosts

- `gallery`: Primary `x86_64-linux` desktop (`workstation`, Sway + `_displays.nix`, `concord` TPROXY, `aqua` on `island.tailscale.gallery:8765`, `direct-net` group).
- `kumo`: VPS with no native IPv4 (routes `0.0.0.0/0` over `wg0` via `chest`); runs `my.ingress` (wildcard `s4r.in`), VictoriaMetrics (direct scrape), Grafana (`g.s4r.in`), `sub-relay` (`relay.s4r.in`), Mastodon, Vaultwarden, Memos, Prosody, ntfy, and `_backup.nix` (`100.64.0.3`).
- `chest`: Lightsail VPS running `sing-box-server`, `concord-server`, and `wg0` NAT exit for `kumo`.
- `kiri`, `moss`, `reef`: Lightsail `concord-server` proxy nodes defined via `mkProxyNode` in `modules/hosts/proxy-nodes.nix`.
- `wren`: `sing-box-server` VPS node.
- `mill`: Media/utility VPS running qBittorrent, dufs, tracker-proxy, and `my.ingress` (wildcard `wren.asia`).
- `mini`: Portable `x86_64-linux` Nix To-Go live ISO (`island-mini`, lightweight Sway + `concord` TPROXY with `secretName = null` + network/ops rescue toolkit; build with `just iso`).

## Guardrails & Known Invariants

- Never print or inspect decrypted `/run/kix/files/*` or `$CREDENTIALS_DIRECTORY/*` secret values.
- **Nix flakes & untracked files**: `import-tree` finds `.nix` files under `modules/`, and Nix flake evaluation only includes git-tracked files (stage new files with `git add` when testing).
- **Grafana (`modules/services/monitoring.nix`)**: Always set an explicit static `uid` on provisioned datasources and keep `prune = true`. Changing a datasource `uid` against an existing `grafana.db` breaks startup (`Datasource provisioning error: data source not found`).
- **`concord` TPROXY (`modules/services/concord.nix`)**: `198.18.0.0/15` (FakeIPv4) must be marked `0x1` before `direct-net` and Tailscale (`0x80000`) bypass rules, because `systemd-resolved` caches FakeIPs system-wide. Keep FakeIPv4-only (do not enable `fc00::/18` FakeIPv6; Chromium LNA blocks `fc00::/7` with `-385 ERR_BLOCKED_BY_LOCAL_NETWORK_ACCESS_CHECKS` in CEF/Electron apps like Spotify).
- **`sub-relay` (`modules/services/sub-relay.nix`)**: Keep stripping `Authorization`, `X-Target-Host`, `Cdn-Loop`, and `Cf-*` headers before proxying upstream.
