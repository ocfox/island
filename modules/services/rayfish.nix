{ config, ... }:
let
  island = config.island;
in
{
  # Rayfish: serverless P2P mesh VPN powered by Iroh (QUIC + Ed25519 identity IPv6 + .ray Magic DNS).
  # Uses fwmark 0x80000/0xff0000, already bypassed by concord.nix TPROXY rules.
  flake.modules.nixos.rayfish =
    {
      config,
      lib,
      pkgs,
      ...
    }:
    let
      cfg = config.services.rayfish;
      ray = lib.getExe cfg.package;
      relayStr = lib.concatStringsSep "," cfg.relays;
      # Note: `ray config set/unset` persists settings to /var/lib/rayfish/config/settings.toml.
      # Restart-only keys (`relay`, `mesh-offload`, `tcp-congestion`) take effect on the next
      # `systemctl restart rayfish` (perform once after changing those options).
      configureScript = pkgs.writeShellScript "rayfish-configure" ''
        set -euo pipefail

        # Wait briefly for the control socket after daemon startup.
        for _ in $(seq 1 30); do
          if [ -S /var/run/rayfish/rayfish.sock ]; then
            break
          fi
          sleep 0.2
        done

        [ -S /var/run/rayfish/rayfish.sock ] || {
          echo "rayfish-configure: control socket did not appear" >&2
          exit 0
        }

        get_val() {
          ${ray} config get --system "$1" 2>/dev/null || true
        }

        set_if_diff() {
          local key="$1" want="$2"
          local cur
          cur="$(get_val "$key" | tail -n 1 | xargs || true)"
          if [ "$cur" != "$want" ]; then
            ${ray} config set --system "$key" "$want" || true
          fi
        }

        set_if_diff "dns" "${cfg.dns}"
        set_if_diff "mesh-offload" "${if cfg.meshOffload then "on" else "off"}"
        set_if_diff "tcp-congestion" "${cfg.tcpCongestion}"
        set_if_diff "v4-bridge" "${if cfg.v4Bridge then "on" else "off"}"
        set_if_diff "auto-update" "off"

        ${
          if cfg.relays != [ ] then
            ''
              relay_flag="${if cfg.replaceRelays then "--replace" else ""}"
              cur_relay="$(get_val "relay" | tail -n 1 | xargs || true)"
              want_suffix="${if cfg.replaceRelays then "(replace)" else "(augment)"}"
              if [ "$cur_relay" != "${relayStr} $want_suffix" ]; then
                ${ray} config set --system $relay_flag "relay" "${relayStr}" || true
              fi
            ''
          else
            ''
              cur_relay="$(get_val "relay" | tail -n 1 | xargs || true)"
              if [ "$cur_relay" != "<default>" ]; then
                ${ray} config unset --system "relay" || true
              fi
            ''
        }

        ${lib.optionalString (cfg.operator != null) ''
          ${ray} set-operator --system "${cfg.operator}" >/dev/null 2>&1 || true
        ''}
      '';
    in
    {
      options.services.rayfish = {
        enable = lib.mkEnableOption "Rayfish P2P mesh VPN daemon (Iroh-powered)";

        package = lib.mkOption {
          type = lib.types.package;
          default = pkgs.rayfish;
          description = "Rayfish package to run.";
        };

        relays = lib.mkOption {
          type = lib.types.listOf lib.types.str;
          default = island.mesh.relays;
          description = "Custom iroh-relay server URLs (empty uses Rayfish/Iroh defaults).";
        };

        replaceRelays = lib.mkOption {
          type = lib.types.bool;
          default = true;
          description = "Replace built-in public relays instead of augmenting them.";
        };

        dns = lib.mkOption {
          type = lib.types.enum [
            "on"
            "partial"
            "off"
          ];
          default = "partial";
          description = "Magic DNS mode (`partial` resolves explicit .ray names without search domains).";
        };

        meshOffload = lib.mkOption {
          type = lib.types.bool;
          default = true;
          description = "Enable Linux TUN and mesh QUIC offload.";
        };

        tcpCongestion = lib.mkOption {
          type = lib.types.enum [
            "system"
            "bbr"
          ];
          default = "bbr";
          description = "TCP congestion control for mesh fallback paths.";
        };

        v4Bridge = lib.mkOption {
          type = lib.types.bool;
          default = false;
          description = "Bridge IPv4-only local listeners over the IPv6 mesh.";
        };

        operator = lib.mkOption {
          type = lib.types.nullOr lib.types.str;
          default = config.my.name or null;
          description = "Local user authorized to run `ray` without sudo.";
        };
      };

      config = lib.mkIf cfg.enable {
        environment.systemPackages = [ cfg.package ];

        systemd.services.rayfish = {
          description = "Rayfish P2P Mesh VPN Daemon";
          after = [ "network-online.target" ];
          wants = [ "network-online.target" ];
          wantedBy = [ "multi-user.target" ];
          serviceConfig = {
            Type = "simple";
            StateDirectory = "rayfish";
            RuntimeDirectory = "rayfish";
            Environment = [
              "HOME=/var/lib/rayfish"
              "RAYFISH_CONFIG_DIR=/var/lib/rayfish/config"
            ];
            ExecStart = "${ray} daemon --system";
            ExecStartPost = "+${configureScript}";
            ExecStopPost = "-${ray} daemon --cleanup --system";
            Restart = "always";
            RestartSec = "3s";
          };
        };
      };
    };
}
