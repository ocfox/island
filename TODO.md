# TODO

Remaining manual follow-ups (everything automatable is already applied):

- [ ] **Re-seal `kix` secrets with YubiKey**: run `just seal` to prune deleted secret hashes (`grafana-admin`, `grafana-secret-key`, `lived-secret`) from `secrets/cache/kumo.json` and bundles.
- [ ] **Switch `gallery` & clean runtime state**:
  - Run `just switch`.
  - Restart `deployd` once (`sudo systemctl restart deployd`) so `DEPLOY_DETACH=1` takes effect (`restartIfChanged = false`).
  - Remove `~/.config/lived/secret` if no longer needed.
- [ ] **Clean `kumo` runtime state after deploy**:
  - Remove `/var/lib/grafana` and VictoriaMetrics data dir.
  - Verify `postgresql` restarts cleanly without `pg_stat_statements`.
  - Remove `g.s4r.in` DNS record if unused.
