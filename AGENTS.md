# island

Personal NixOS flake managing desktop and VPS hosts (`flake-parts` + `import-tree` dendritic layout).

## Structure

- `flake.nix`: Minimal entry; `import-tree ./modules` auto-loads every `.nix` file under `modules/`.
- `modules/flake-parts/`: Core flake wiring (`nixos.nix`, `flake-parts.nix`, `kix.nix`, `systems.nix`, `devshell.nix`).
- `modules/base/`, `modules/desktop/`, `modules/services/`, `modules/presets.nix`: Reusable `flake.modules.nixos.<name>` modules.
- `modules/hosts/<host>/`: Host definitions via `hosts.<name> = { system; stateVersion; useBase ? true; module = ...; };`. Automatically imports `flake.modules.nixos.base` (unless `useBase = false`) and `flake.modules.nixos.<name>` if defined.
- `pkgs/`: Custom derivations auto-loaded as `pkgs.local.<name>` via `self.overlays.default`. Versions/hashes live in `pkgs/sources.json`, updated by `./pkgs/update.py`.
- `secrets/`: `kix` v2 age-encrypted secrets (`*.age`), served via `kix.socket` (`LoadCredential=`) or materialized to `/run/kix/files/<name>` on noswap tmpfs when `materialize = true`.

## Commands

- `just check`: Run `nix flake check`.
- `just test [host]` / `just switch [host]`: Run `nixos-rebuild test|switch` (local host when `host` is omitted; `--target-host <host> --sudo` when provided).
- `just status` / `just edit <id|file>` / `just seal`: Inspect, edit, or re-seal `kix` secrets (requires YubiKey).
- `just update [pkg]`: Update `pkgs/sources.json` via `./pkgs/update.py`.

## Hosts

- `gallery`: Primary `x86_64-linux` desktop (Sway, `concord` TPROXY, `aqua` daemon on `100.64.0.1:8765`, `direct-net` group).
- `kumo`: VPS with no native IPv4 (routes `0.0.0.0/0` over `wg0` via `chest`); runs Caddy, VictoriaMetrics, Grafana (`g.s4r.in`), `sub-relay` (`relay.s4r.in`), Mastodon, Vaultwarden, Memos, Prosody, ntfy (`100.64.0.3`).
- `chest`, `wren`: `sing-box-server` VPS nodes.
- `mill`, `mini`: Utility/minimal VPS nodes (`mini` sets `useBase = false`).

## Guardrails & Known Invariants

- Never print or inspect decrypted `/run/kix/files/*` or `$CREDENTIALS_DIRECTORY/*` secret values.
- **Nix flakes & untracked files**: `import-tree` finds `.nix` files under `modules/`, and Nix flake evaluation only includes git-tracked files (stage new files with `git add` when testing).
- **Grafana (`modules/services/monitoring.nix`)**: Always set an explicit static `uid` on provisioned datasources and keep `prune = true`. Changing a datasource `uid` against an existing `grafana.db` breaks startup (`Datasource provisioning error: data source not found`).
- **`sing-box` TPROXY (`modules/services/sing-box.nix`)**: `198.18.0.0/15` (FakeIPv4) must be marked `0x1` before `direct-net` and Tailscale (`0x80000`) bypass rules, because `systemd-resolved` caches FakeIPs system-wide. Keep FakeIPv4-only in `~/dev/aptor` (do not enable `fc00::/18` FakeIPv6; Chromium LNA blocks `fc00::/7` with `-385 ERR_BLOCKED_BY_LOCAL_NETWORK_ACCESS_CHECKS` in CEF/Electron apps like Spotify).
- **`sub-relay` (`modules/services/sub-relay.nix`)**: Keep stripping `Authorization`, `X-Target-Host`, `Cdn-Loop`, and `Cf-*` headers before proxying upstream.
