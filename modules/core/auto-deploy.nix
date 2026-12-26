{ config, ... }:
let
  island = config.island;
in
{
  # Zero-eval pull deployer: fetches a CI-published store path manifest,
  # pulls signed binaries from Cachix (max-jobs = 0, safe on 512MB VPSes),
  # runs `test` under a rollback watchdog, executes health checks, then
  # promotes the tested generation to the system profile and bootloader.
  flake.modules.nixos.auto-deploy =
    {
      config,
      lib,
      pkgs,
      ...
    }:
    let
      cfg = config.my.autoDeploy;
      ntfyUrl =
        if (config.services.ntfy.enable or false) then
          "http://127.0.0.1:${toString config.services.ntfy.port}/ci"
        else
          "https://ntfy.${island.domains.primary}/ci";
      host = config.networking.hostName;
      deployScript = pkgs.writeShellScript "island-auto-deploy" ''
        set -uo pipefail

        state_dir=/var/lib/island-deploy
        last_applied="$state_dir/last-applied"
        last_failed="$state_dir/last-failed"
        last_pull_alert="$state_dir/last-pull-alert"
        host="${host}"
        manifest_url="${cfg.manifestUrl}"

        notify() {
          local title="$1" tags="$2" priority="$3" body="$4"
          curl -fsS -m 10 \
            -H "Title: $title" \
            -H "Tags: $tags" \
            -H "Priority: $priority" \
            -d "$body" \
            "${ntfyUrl}" || true
        }

        manifest="$(curl -fsSL -m 20 "$manifest_url")" || {
          echo "auto-deploy: failed to fetch manifest from $manifest_url"
          exit 0
        }

        rev="$(printf '%s' "$manifest" | jq -r '.rev // empty')"
        target="$(printf '%s' "$manifest" | jq -r --arg h "$host" '.hosts[$h] // empty')"
        short_rev="''${rev:0:7}"

        if [ -z "$target" ]; then
          echo "auto-deploy: no entry for host $host in manifest"
          exit 0
        fi

        case "$target" in
          /nix/store/*-nixos-system-*) ;;
          *)
            echo "auto-deploy: invalid store path for $host: $target"
            exit 1
            ;;
        esac

        current="$(readlink -f /nix/var/nix/profiles/system)"
        recorded="$(cat "$last_applied" 2>/dev/null || true)"
        failed="$(cat "$last_failed" 2>/dev/null || true)"

        if [ "$target" = "$recorded" ] || [ "$target" = "$current" ]; then
          if [ "$target" != "$recorded" ]; then
            printf '%s\n' "$target" > "$last_applied"
          fi
          rm -f "$last_failed" "$last_pull_alert"
          exit 0
        fi

        if [ "$target" = "$failed" ]; then
          echo "auto-deploy: skipping previously failed target $target ($short_rev)"
          exit 0
        fi

        echo "auto-deploy: pulling $target ($short_rev) without local evaluation/building"
        if ! nix-store --realise "$target" --option max-jobs 0; then
          prev_alert="$(cat "$last_pull_alert" 2>/dev/null || true)"
          if [ "$prev_alert" != "$target" ]; then
            printf '%s\n' "$target" > "$last_pull_alert"
            notify "deploy: $host pull failed" "warning" "high" \
              "[$short_rev] Failed to realise $target from binary cache (max-jobs=0)"
          fi
          exit 1
        fi

        if [ ! -x "$current/bin/switch-to-configuration" ]; then
          echo "auto-deploy: current system lacks switch-to-configuration: $current"
          exit 1
        fi

        # Arm rollback watchdog before touching live services.
        systemctl stop island-deploy-rollback.timer 2>/dev/null || true
        systemctl reset-failed island-deploy-rollback.service island-deploy-rollback.timer 2>/dev/null || true
        if ! systemd-run --unit=island-deploy-rollback --on-active="${cfg.rollbackDelay}" \
          "$current/bin/switch-to-configuration" test; then
          echo "auto-deploy: failed to arm rollback timer"
          exit 1
        fi

        rollback() {
          local reason="$1"
          printf '%s\n' "$target" > "$last_failed"
          "$current/bin/switch-to-configuration" test || true
          systemctl stop island-deploy-rollback.timer 2>/dev/null || true
          systemctl reset-failed island-deploy-rollback.service island-deploy-rollback.timer 2>/dev/null || true
          notify "deploy: $host rolled back" "x" "high" \
            "[$short_rev] $reason; reverted to $(basename "$current")"
          exit 1
        }

        echo "auto-deploy: testing $target ($short_rev)"
        if ! "$target/bin/switch-to-configuration" test; then
          rollback "switch-to-configuration test failed"
        fi

        ${lib.optionalString (cfg.healthCheck != "") ''
          echo "auto-deploy: running health check for $host"
          hc_ok=0
          for attempt in $(seq 1 10); do
            if (
              set -euo pipefail
              ${cfg.healthCheck}
            ); then
              hc_ok=1
              break
            fi
            echo "auto-deploy: health check attempt $attempt/10 failed; retrying in 3s"
            sleep 3
          done
          if [ "$hc_ok" -ne 1 ]; then
            rollback "health check failed"
          fi
        ''}

        # Disarm rollback watchdog, then persist tested generation to profile & bootloader.
        systemctl stop island-deploy-rollback.timer 2>/dev/null || true
        systemctl reset-failed island-deploy-rollback.service island-deploy-rollback.timer 2>/dev/null || true

        if ! nix-env -p /nix/var/nix/profiles/system --set "$target"; then
          rollback "failed to update system profile"
        fi

        if ! "$target/bin/switch-to-configuration" boot; then
          nix-env -p /nix/var/nix/profiles/system --set "$current" || true
          rollback "switch-to-configuration boot failed"
        fi

        printf '%s\n' "$target" > "$last_applied"
        rm -f "$last_failed" "$last_pull_alert"
        echo "auto-deploy: promoted $target ($short_rev) to boot"
        notify "deploy: $host switched" "white_check_mark" "default" \
          "[$short_rev] $(basename "$target") passed test & health check"
      '';
    in
    {
      options.my.autoDeploy = {
        enable = lib.mkEnableOption "zero-eval pull auto-deployment from CI manifest";

        pollInterval = lib.mkOption {
          type = lib.types.str;
          default = "10min";
          description = "systemd OnUnitActiveSec interval between manifest checks.";
        };

        manifestUrl = lib.mkOption {
          type = lib.types.str;
          default = "https://github.com/ocfox/island/releases/download/deploy/manifest.json";
          description = "URL of the CI-published deploy manifest JSON.";
        };

        rollbackDelay = lib.mkOption {
          type = lib.types.str;
          default = "120s";
          description = "Rollback watchdog delay before reverting an unconfirmed test activation.";
        };

        healthCheck = lib.mkOption {
          type = lib.types.lines;
          default = "";
          description = "Shell commands run after `test` activation; non-zero exit triggers rollback.";
        };
      };

      config = lib.mkIf cfg.enable {
        systemd.services.island-auto-deploy = {
          description = "Pull and activate CI-verified NixOS system generation";
          after = [ "network-online.target" ];
          wants = [ "network-online.target" ];
          # Never kill an in-flight deploy while it promotes itself to boot.
          restartIfChanged = false;
          stopIfChanged = false;
          path = [
            config.nix.package
            config.systemd.package
            pkgs.coreutils
            pkgs.curl
            pkgs.jq
            pkgs.iproute2
            pkgs.iputils
            pkgs.util-linux
          ];
          serviceConfig = {
            Type = "oneshot";
            StateDirectory = "island-deploy";
            ExecStart = deployScript;
          };
        };

        systemd.timers.island-auto-deploy = {
          wantedBy = [ "timers.target" ];
          timerConfig = {
            OnBootSec = "2min";
            OnUnitActiveSec = cfg.pollInterval;
            RandomizedDelaySec = "30s";
            Persistent = false;
          };
        };
      };
    };
}
