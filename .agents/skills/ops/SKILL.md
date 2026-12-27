---
name: ops
description: >-
  Runbook for troubleshooting services and networking on island hosts (kumo monitoring/Caddy/WG HA/deploy-coordinator,
  moss/reef iroh-relay, gallery concord/Rayfish/aqua). Use when diagnosing 502s, Rayfish disconnects,
  Aqua metrics gaps, WireGuard exit failover, or push deploy failures.
---

# Island Ops Runbook

## Mesh & Relays (`rayfish` + `iroh-relay`)

- All 8 active hosts belong to the closed `island` Rayfish mesh (`ray status --system`, `ray ping --system <host>`).
- Config lives in `/var/lib/rayfish/config` (`RAYFISH_CONFIG_DIR`) because `/etc` is immutable erofs.
- Relays are strictly self-hosted (`--replace`): `https://iroh-moss.s4r.in` and `https://iroh-reef.s4r.in` (TCP `443` + UDP `7842`; `concord-server` uses UDP `443` so there is no conflict).
- Check relays: `ssh moss systemctl status iroh-relay`, `ssh reef systemctl status iroh-relay`, `curl -fsSI https://iroh-moss.s4r.in`.
- Rayfish hardcodes `127.0.0.1:9090` for its Prometheus/OpenMetrics endpoint; do not bind other services to `9090`.
- Re-apply mesh firewall rules from `gallery`: `ray apply --system <spec.yaml>` (and `ray firewall list --system`).

## `kumo` (Monitoring, Grafana, WG HA, Deploy Coordinator)

- **IPv4 Exit HA (`wg-exit-guard`)**:
  - Primary: `wg1` -> `reef` (`10.99.1.1`). Backup: `wg0` -> `chest` (`10.99.0.1`).
  - Check active exit: `cat /run/wg-exit-guard/active`, `ip -4 route`, `sudo wg show`.
  - Check egress IPv4: `curl -4 -fsS https://api.ipify.org`.
- **VictoriaMetrics & Grafana (`g.s4r.in`)**:
  - VictoriaMetrics listens on `127.0.0.1:8428` (with `-enableTCP6` for Rayfish IPv6 targets).
  - Check targets: `curl -fsS http://127.0.0.1:8428/api/v1/targets`.
  - Keep datasource static `uid = "VictoriaMetrics"` and `prune = true`.
- **Push Deploy Coordinator (`deploy.s4r.in/hook`)**:
  - `services.webhook` (Go) runs on `127.0.0.1:9444` behind Caddy (Cloudflare orange-cloud AAAA so IPv4 GitHub Actions runners reach it).
  - Logs: `journalctl -u webhook -n 100` (per-host logs in `/run/island-deploy/<host>.log`).
  - Dispatches waves over Rayfish SSH using restricted `ForceCommand` key + `deploy-rs` `activate` (`kiri` -> `moss/wren/mill/chest` -> `reef` -> `gallery` -> `kumo`).

## `gallery` (`concord`, `aqua`, `rayfish`)

- **`concord` TPROXY**:
  - `external-controller` is patched to `127.0.0.1:9091` (to avoid Rayfish's `127.0.0.1:9090`).
  - `198.18.0.0/15` (FakeIPv4) must be marked `0x1` before `direct-net` and `ray*` / `0x80000` bypass rules.
- **`aqua`**:
  - Runs as a user service (`systemctl --user status aqua`), bound to bracketed Rayfish IPv6 (`[292:5dba:...]:8765`).
  - Only `kumo` is allowed to reach TCP `8765` in Rayfish's firewall.
  - Verify from `kumo`: `curl -6 -fsS "http://[292:5dba:5f0f:c925:105d:57b:3934:89b1]:8765/metrics" | head`.

## `kix` Live Secret Note

- When adding a brand-new `kix` secret to a running host, restart `kix.socket` if `kix-file-<name>.service` or `LoadCredential` reports `No such file or directory` under `/run/kix/sock/`.
