{ ... }:
{
  flake.modules.nixos.sing-box =
    {
      config,
      lib,
      pkgs,
      ...
    }:
    let
      cfg = config.services.sing-box;
      singboxNft = pkgs.writeText "singbox.nft" ''
        table inet singbox {
          chain prerouting {
            type filter hook prerouting priority mangle; policy accept;
            iif "lo" meta mark != 0x1 accept
            meta l4proto { tcp, udp } meta mark 0x1 tproxy to :7895 accept
          }
          chain output {
            type route hook output priority mangle; policy accept;
            # Bypass self-traffic from sing-box outbounds (configured with routing_mark = 255 / 0xff) to prevent loops
            meta mark 0xff accept
            # FakeIP ranges only exist inside sing-box TPROXY; never let bypass marks/groups skip TPROXY for them
            ip daddr 198.18.0.0/15 meta l4proto { tcp, udp } meta mark set 0x1 accept
            ip6 daddr fc00::/18 meta l4proto { tcp, udp } meta mark set 0x1 accept
            # Bypass processes running under the direct-net group (e.g. P2P / BitTorrent clients)
            meta skgid "direct-net" accept
            # Bypass Tailscale overlay traffic and underlay WireGuard sockets
            oifname "tailscale0" accept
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
      meta.maintainers = [ "ocfox" ];
      disabledModules = [ "services/networking/sing-box.nix" ];

      options.services.sing-box.enable = lib.mkEnableOption "sing-box transparent proxy";

      config = lib.mkIf cfg.enable {
        kix.secrets.sing-box.mode = "640";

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

        users.users.sing-box = {
          isSystemUser = true;
          group = "sing-box";
        };
        users.groups.sing-box = { };
        users.groups.direct-net = { };
        users.users.${config.my.name}.extraGroups = [ "direct-net" ];

        systemd.services.sing-box = {
          description = "sing-box transparent proxy";
          unitConfig.ConditionPathExists = "/var/lib/sing-box/config.json";
          after = [ "network.target" ];
          wantedBy = [ "multi-user.target" ];
          serviceConfig = {
            User = "sing-box";
            Group = "sing-box";
            ExecStartPre = [
              "+-${pkgs.nftables}/bin/nft delete table inet singbox"
              "+${pkgs.nftables}/bin/nft -f ${singboxNft}"
            ];
            ExecStart = "${lib.getExe pkgs.sing-box} run -c /var/lib/sing-box/config.json -D /var/lib/sing-box";
            ExecStopPost = [
              "+-${pkgs.nftables}/bin/nft delete table inet singbox"
            ];
            Restart = "always";
            RestartSec = "3s";
            TimeoutStopSec = "5s";
            StateDirectory = "sing-box";
            AmbientCapabilities = [
              "CAP_NET_ADMIN"
              "CAP_NET_BIND_SERVICE"
              "CAP_NET_RAW"
            ];
            CapabilityBoundingSet = [
              "CAP_NET_ADMIN"
              "CAP_NET_BIND_SERVICE"
              "CAP_NET_RAW"
            ];
          };
        };

        systemd.services.sing-box-sync = {
          description = "Sync sing-box config from aptor";
          after = [
            "network-online.target"
            "kix-activate.service"
          ];
          wants = [
            "network-online.target"
            "kix-activate.service"
          ];
          restartIfChanged = false;
          stopIfChanged = false;
          path = with pkgs; [
            curl
            coreutils
            systemd
            sing-box
          ];
          serviceConfig = {
            Type = "oneshot";
            Group = "direct-net";
            ExecStart = pkgs.writeShellScript "sing-box-sync" ''
              install -d -o sing-box -g sing-box -m 0750 /var/lib/sing-box
              trap 'rm -f /var/lib/sing-box/config.json.tmp' EXIT
              KEY=$(tr -d ' \n\r' < ${config.kix.secrets.sing-box.path})
              if [ -n "$KEY" ]; then
                if printf 'url = "https://aptor.s4r.in/tproxy/%s"\n' "$KEY" | curl --connect-timeout 5 --max-time 15 -fsSL -K - -o /var/lib/sing-box/config.json.tmp; then
                  if sing-box check -c /var/lib/sing-box/config.json.tmp; then
                    mv /var/lib/sing-box/config.json.tmp /var/lib/sing-box/config.json
                    chown sing-box:sing-box /var/lib/sing-box/config.json
                    chmod 600 /var/lib/sing-box/config.json
                    systemctl try-restart sing-box.service || true
                  fi
                fi
              fi
            '';
          };
        };
      };
    };
}
