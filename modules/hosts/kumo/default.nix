{ self, config, lib, ... }:
let
  island = config.island;
  isExitReady =
    e:
    e.server.publicKey != ""
    && e.client.publicKey != ""
    && builtins.pathExists (self + "/secrets/${e.server.secretName}.age")
    && builtins.pathExists (self + "/secrets/${e.client.secretName}.age");
  activeExits = lib.filter isExitReady island.wireguard.kumoExits;
in
{
  hosts.kumo = {
    system = "x86_64-linux";
    stateVersion = "25.11";
    module =
      { config, pkgs, ... }:
      let
        exitGuardScript = pkgs.writeShellScript "wg-exit-guard" ''
          set -euo pipefail
          state_dir=/run/wg-exit-guard
          mkdir -p "$state_dir"

          exits=(${
            lib.concatStringsSep " " (
              lib.imap0 (
                idx: e: "${e.iface}:${e.client.ip}:${toString (201 + idx)}:${e.name}"
              ) activeExits
            )
          })
          fallback_iface="${(builtins.head activeExits).iface}"

          ensure_probe_routes() {
            for entry in "''${exits[@]}"; do
              IFS=: read -r iface src table name <<<"$entry"
              if ip link show "$iface" >/dev/null 2>&1; then
                ip -4 route replace default dev "$iface" table "$table"
                if ! ip -4 rule show from "$src" table "$table" | grep -q "lookup $table"; then
                  ip -4 rule add pref "$table" from "$src" table "$table"
                fi
              fi
            done
          }

          probe_exit() {
            local iface="$1" src="$2"
            ip link show "$iface" >/dev/null 2>&1 || return 1
            ping -c 1 -W 2 -I "$src" 1.1.1.1 >/dev/null 2>&1 \
              || ping -c 1 -W 2 -I "$src" 8.8.8.8 >/dev/null 2>&1
          }

          while true; do
            ensure_probe_routes
            best=""
            best_name=""
            for entry in "''${exits[@]}"; do
              IFS=: read -r iface src table name <<<"$entry"
              if probe_exit "$iface" "$src"; then
                best="$iface"
                best_name="$name"
                break
              fi
            done

            if [ -z "$best" ]; then
              best="$fallback_iface"
              best_name="fallback($fallback_iface)"
            fi

            # Re-read the kernel route each iteration so restarts of systemd-networkd
            # or manual flushes are healed automatically.
            cur_dev="$(ip -4 route show default | awk '/^default / {for (i = 1; i < NF; i++) if ($i == "dev") {print $(i+1); exit}}')"
            if [ "$best" != "$cur_dev" ]; then
              ip -4 route replace default dev "$best"
              printf '%s\n' "$best_name" > "$state_dir/active"
              echo "wg-exit-guard: switched IPv4 default route to $best_name ($best) (was ''${cur_dev:-none})"
            fi

            sleep 5
          done
        '';
      in
      {
        imports = (
          with self.modules.nixos; [
            vps
            rayfish
            shell
            disko
            ingress
            memos
            vaultwarden
            misskey
            monitoring
            ntfy
            xmpp
            deploy-coordinator
          ]
        ) ++ [ ./_backup.nix ];

        services.rayfish.enable = true;
        services.deploy-coordinator.enable = true;
        services.deploy-agent = {
          detach = true;
          healthCheck = ''
            ip link show wg1 >/dev/null || ip link show wg0 >/dev/null
            for svc in caddy postgresql vaultwarden memos misskey ntfy-sh prosody victoriametrics; do
              systemctl is-active --quiet "$svc"
            done
          '';
        };

        disko.layout = {
          device = "/dev/sda";
          swapSize = "2G";
        };

        zramSwap.algorithm = "lz4";

        boot.kernel.sysctl = {
          "net.ipv4.ip_forward" = 1;
          "net.ipv6.conf.all.forwarding" = 1;
        };

        networking.nftables.filter = {
          trustedInterfaces = map (e: e.iface) activeExits;
          allowedTCPPorts = [
            22
            80
            443
            5222
            5269
          ];
          allowedUDPPorts = [ 443 ];
          extraForwardRules = ''
            ct state { established, related } accept
            ct state invalid drop

            iifname "podman*" accept
            iifname "netavark*" accept
          '';
        };

        systemd.network.networks."10-eth0" = {
          address = [
            "2401:b60:e0fd:11::2/64"
            "2401:b60:e0fd:151::2/64"
            "2401:b60:e0fd:3d::2/64"
            "2401:b60:e0fd:2b::2/64"
          ];
          networkConfig = {
            DHCP = "no";
            IPv6AcceptRA = false;
          };
          routes = [ { Gateway = "2401:b60:e0fd:11::1"; } ];
        };

        # The DC gives no IPv4 at all, so IPv4 egress comes over kernel WireGuard
        # tunnels riding IPv6 (reef primary, chest backup).
        # wg-exit-guard manages the single default IPv4 route with automatic failover.
        kix.secrets = lib.listToAttrs (
          map (e: {
            name = e.client.secretName;
            value.materialize = true;
          }) activeExits
        );
        networking.wireguard.interfaces = lib.listToAttrs (
          map (e: {
            name = e.iface;
            value = {
              ips = [ "${e.client.ip}/24" ];
              allowedIPsAsRoutes = false;
              privateKeyFile = config.kix.secrets.${e.client.secretName}.path;
              peers = [
                {
                  publicKey = e.server.publicKey;
                  allowedIPs = [ "0.0.0.0/0" ];
                  endpoint = "[${e.server.endpointV6}]:${toString e.port}";
                  persistentKeepalive = 25;
                }
              ];
            };
          }) activeExits
        );

        my.ingress = {
          enable = true;
          wildcards = [ island.domains.primary ];
        };

        services.ntfy.enable = true;
        services.vaultwarden.enable = true;
        services.memos.enable = true;
        services.xmpp.enable = true;
        services.misskey = {
          enable = true;
          database.createLocally = true;
          redis.createLocally = true;
          settings = {
            url = "https://${island.domains.social}/";
            port = 3030;
            id = "aidx";
            redis.port = 6379;
          };
        };

        services.monitoring-stack.enable = true;

        # Crash alerts to ntfy for critical system services + IPv4 exit failover guard
        systemd.services =
          lib.genAttrs
            [
              "caddy"
              "prosody"
              "postgresql"
              "vaultwarden"
              "memos"
              "misskey"
              "systemd-networkd"
            ]
            (_: { onFailure = [ "notify-failure@%p.service" ]; })
          // lib.optionalAttrs (activeExits != [ ]) {
            wg-exit-guard = {
              description = "Failover guard for kumo IPv4 WireGuard exit routes";
              after = map (e: "wireguard-${e.iface}.service") activeExits;
              wants = map (e: "wireguard-${e.iface}.service") activeExits;
              wantedBy = [ "multi-user.target" ];
              path = [
                pkgs.coreutils
                pkgs.gawk
                pkgs.gnugrep
                pkgs.iproute2
                pkgs.iputils
              ];
              serviceConfig = {
                Type = "simple";
                ExecStart = exitGuardScript;
                Restart = "always";
                RestartSec = "2s";
              };
            };
          };
      };
  };
}
