{ ... }:
{
  flake.modules.nixos.concord =
    {
      config,
      lib,
      pkgs,
      ...
    }:
    let
      cfg = config.services.concord;
      concordNft = pkgs.writeText "concord.nft" ''
        table inet concord
        delete table inet concord
        table inet concord {
          chain prerouting {
            type filter hook prerouting priority mangle; policy accept;
            iif "lo" meta mark != 0x1 accept
            meta nfproto ipv4 meta l4proto { tcp, udp } meta mark 0x1 tproxy ip to 127.0.0.1:${toString cfg.tproxyPort} accept
            meta nfproto ipv6 meta l4proto { tcp, udp } meta mark 0x1 tproxy ip6 to [::1]:${toString cfg.tproxyPort} accept
          }
          chain output {
            type route hook output priority mangle; policy accept;
            # Bypass self-traffic from concord outbounds (configured with routing-mark = 255 / 0xff) to prevent loops
            meta mark 0xff accept
            # FakeIPv4 range only exists inside concord TPROXY; never let bypass marks/groups skip TPROXY for it
            ip daddr 198.18.0.0/15 meta l4proto { tcp, udp } meta mark set 0x1 accept
            # Bypass processes running under the direct-net group (e.g. P2P / BitTorrent clients)
            meta skgid "direct-net" accept
            # Bypass overlay traffic and underlay sockets (Rayfish runs with Group=direct-net
            # below so unmarked STUN/net_report sockets bypass TPROXY cleanly across restarts).
            oifname "ray*" accept
            meta mark and 0xff0000 == 0x80000 accept
            # Bypass systemd-resolved stub listeners so local cache and MagicDNS work;
            # resolved's own upstream port-53 queries still get intercepted below.
            ip daddr { 127.0.0.53, 127.0.0.54 } accept
            # Intercept port 53 DNS queries to prevent GFW DNS poisoning
            udp dport 53 meta mark set 0x1
            tcp dport 53 meta mark set 0x1
            # Bypass private, local, and Tailscale networks
            ip daddr { 127.0.0.0/8, 10.0.0.0/8, 172.16.0.0/12, 192.168.0.0/16, 100.64.0.0/10, 224.0.0.0/4, 255.255.255.255/32 } accept
            ip6 daddr { ::1/128, fc00::/7, fe80::/10, ff00::/8 } accept
            # Mark all other outbound TCP and UDP traffic for TPROXY interception
            meta l4proto { tcp, udp } meta mark set 0x1
          }
        }
      '';
    in
    {
      options.services.concord = {
        enable = lib.mkEnableOption "concord transparent proxy";
        package = lib.mkOption {
          type = lib.types.package;
          default = pkgs.local.concord;
          description = "Concord package to run";
        };
        secretName = lib.mkOption {
          type = lib.types.nullOr lib.types.str;
          default = "concord";
          description = "Name of the kix secret containing the Concord YAML configuration (null to use configFile directly)";
        };
        configFile = lib.mkOption {
          type = lib.types.str;
          default = "/var/lib/concord/config.yaml";
          description = "Path to the Concord YAML configuration file when secretName is null";
        };
        tproxyPort = lib.mkOption {
          type = lib.types.port;
          default = 7895;
          description = "TPROXY listening port (must match tproxy listeners or tproxy-port in the YAML config)";
        };
        findProcessMode = lib.mkOption {
          type = lib.types.enum [
            "always"
            "strict"
            "off"
          ];
          default = "strict";
          description = "Concord find-process-mode (strict/always grants CAP_SYS_PTRACE and CAP_DAC_READ_SEARCH for cross-UID /proc lookups)";
        };
        dashboard = lib.mkOption {
          type = lib.types.nullOr lib.types.package;
          default = pkgs.local.conbord;
          description = "Static Clash dashboard package served by concord at /ui/ (null to disable)";
        };
      };

      config = lib.mkIf cfg.enable (
        let
          useKix = cfg.secretName != null;
          useDashboard = cfg.dashboard != null;
          caps = [
            "CAP_NET_ADMIN"
            "CAP_NET_BIND_SERVICE"
            "CAP_NET_RAW"
          ]
          ++ lib.optionals (cfg.findProcessMode != "off") [
            "CAP_SYS_PTRACE"
            "CAP_DAC_READ_SEARCH"
          ];
          concordCompose = (pkgs.formats.yaml { }).generate "concord-compose.yaml" {
            compose.patch = [
              {
                op = "replace";
                path = "/routing-mark";
                value = 255;
              }
              {
                # Rayfish hardcodes 127.0.0.1:9090 for its Prometheus metrics endpoint.
                op = "replace";
                path = "/external-controller";
                value = "127.0.0.1:9091";
              }
              {
                op = "replace";
                path = "/find-process-mode";
                value = cfg.findProcessMode;
              }
            ]
            ++ lib.optional useDashboard {
              op = "replace";
              path = "/external-ui";
              value = "ui";
            };
          };
          syncDashboard = pkgs.writeShellScript "concord-sync-ui" ''
            set -euo pipefail
            ui_dir=/var/lib/concord/ui
            stamp=/var/lib/concord/.ui-source
            target=${cfg.dashboard}
            if [ -d "$ui_dir" ] && [ -f "$stamp" ] && [ "$(cat "$stamp")" = "$target" ]; then
              exit 0
            fi
            rm -rf "$ui_dir.new"
            cp -r --no-preserve=mode "$target" "$ui_dir.new"
            rm -rf "$ui_dir"
            mv "$ui_dir.new" "$ui_dir"
            printf '%s\n' "$target" > "$stamp"
          '';
        in
        {
          networking.nftables.enable = true;

          systemd.network.networks."10-tproxy" = {
            matchConfig.Name = "lo";
            routes = [
              {
                Destination = "0.0.0.0/0";
                Type = "local";
                Table = 100;
              }
              {
                Destination = "::/0";
                Type = "local";
                Table = 100;
              }
            ];
            routingPolicyRules = [
              {
                Family = "both";
                FirewallMark = 1;
                Table = 100;
              }
            ];
          };

          users.users.concord = {
            isSystemUser = true;
            group = "concord";
          };
          users.groups.concord = { };
          users.groups.direct-net = { };
          users.users.${config.my.name}.extraGroups = [ "direct-net" ];

          # Pre-seed geodata from nixpkgs to avoid chicken-and-egg GitHub downloads
          # before the proxy is up. Keep `geo-auto-update: false` in the YAML config
          # so these declarative symlinks remain the single source of truth.
          systemd.tmpfiles.settings."10-concord" = {
            "/var/lib/concord".d = {
              user = "concord";
              group = "concord";
              mode = "0755";
            };
            "/var/lib/concord/GeoSite.dat"."L+".argument =
              "${pkgs.v2ray-domain-list-community}/share/v2ray/geosite.dat";
            "/var/lib/concord/Country.mmdb"."L+".argument =
              "${pkgs.dbip-country-lite}/share/dbip/dbip-country-lite.mmdb";
          };

          systemd.services.rayfish.serviceConfig.Group = lib.mkIf (config.services.rayfish.enable or false) "direct-net";

          systemd.services.concord = {
            description = "concord transparent proxy";
            unitConfig = lib.mkIf (!useKix) {
              ConditionPathExists = cfg.configFile;
            };
            after = [ "network.target" ];
            wantedBy = [ "multi-user.target" ];
            serviceConfig = {
              User = "concord";
              Group = "concord";
              ExecStartPre =
                lib.optional useDashboard "${syncDashboard}"
                ++ [
                  "+${pkgs.nftables}/bin/nft -f ${concordNft}"
                ];
              LoadCredential = lib.mkIf (!useKix) "config.yaml:${cfg.configFile}";
              ExecStart = "${lib.getExe cfg.package} run -c %d/config.yaml --compose ${concordCompose} -d /var/lib/concord";
              ExecStopPost = [
                "+-${pkgs.nftables}/bin/nft delete table inet concord"
              ];
              Restart = "always";
              RestartSec = "3s";
              TimeoutStopSec = "5s";
              StateDirectory = "concord";
              AmbientCapabilities = caps;
              CapabilityBoundingSet = caps;
            };
          }
          // lib.optionalAttrs useKix {
            kixCredentials."config.yaml" = cfg.secretName;
          };
        }
      );
    };
}
