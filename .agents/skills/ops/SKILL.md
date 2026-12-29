---
name: ops
description: >-
  Runbook for troubleshooting services and networking on island hosts (kumo Caddy/WG HA/deploy-coordinator,
  moss/reef iroh-relay, gallery concord/Rayfish). Use when diagnosing 502s, Rayfish disconnects,
  WireGuard exit failover, or push deploy failures.
---

# Island Ops Runbook

## Mesh & Relays (`rayfish` + `iroh-relay`)

- All 8 active hosts belong to the closed `island` Rayfish mesh (`ray status --system`, `ray ping --system <host>`).
- Config lives in `/var/lib/rayfish/config` (`RAYFISH_CONFIG_DIR`) because `/etc` is immutable erofs.
- Relays are strictly self-hosted (`--replace`): `https://iroh-moss.s4r.in` and `https://iroh-reef.s4r.in` (TCP `443` + UDP `7842`; `concord-server` uses UDP `443` so there is no conflict).
- Check relays: `ssh moss systemctl status iroh-relay`, `ssh reef systemctl status iroh-relay`, `curl -fsSI https://iroh-moss.s4r.in`.
- Rayfish hardcodes `127.0.0.1:9090` for its Prometheus/OpenMetrics endpoint; do not bind other services to `9090`.
- Re-apply mesh firewall rules from `gallery`: `ray apply --system <spec.yaml>` (and `ray firewall list --system`).

## `kumo` (WG HA, Deploy Coordinator)

- **IPv4 Exit HA (`wg-exit-guard`)**:
  - Primary: `wg1` -> `reef` (`10.99.1.1`). Backup: `wg0` -> `chest` (`10.99.0.1`).
  - Check active exit: `cat /run/wg-exit-guard/active`, `ip -4 route`, `sudo wg show`.
  - Check egress IPv4: `curl -4 -fsS https://api.ipify.org`.
- **Push Deploy Proxy (`deploy.s4r.in/<host>`)**:
  - Pure Caddy path routing on `kumo` (Cloudflare orange-cloud AAAA so IPv4 GitHub Actions runners reach it) forwarding to each node's `deployd` (`:9443`, `127.0.0.1:9443` on `kumo`).
  - Logs on any host: `journalctl -u deployd -n 100`.
  - GitHub Actions runs wave order directly (`kiri` -> `moss/wren/mill/chest` -> `reef` -> `gallery` -> `kumo`).

## `gallery` (`concord`, `rayfish`)

- **`concord` TPROXY**:
  - `external-controller` is patched to `127.0.0.1:9091` (to avoid Rayfish's `127.0.0.1:9090`).
  - `198.18.0.0/15` (FakeIPv4) must be marked `0x1` before `direct-net` and `ray*` / `0x80000` bypass rules.

## `kix` Runtime Layout

- `kix.service` (`oneshot`, `reloadIfChanged = true`) decrypts secrets onto a single `0700 root:root` `noswap,noexec` tmpfs at `/run/kix/<id>` (`0400 root:root`), used directly by `LoadCredential=` (`kixCredentials`) and root-read `EnvironmentFile=` / `privateKeyFile`.
- Stale secrets removed from config are cleaned up automatically; state is tracked in `/run/kix/.state` (`0600 root:root`).
