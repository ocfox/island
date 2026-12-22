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
        table inet concord {
          chain prerouting {
            type filter hook prerouting priority mangle; policy accept;
            iif "lo" meta mark != 0x1 accept
            meta l4proto { tcp, udp } meta mark 0x1 tproxy to :${toString cfg.tproxyPort} accept
          }
          chain output {
            type route hook output priority mangle; policy accept;
            # Bypass self-traffic from concord outbounds (configured with routing-mark = 255 / 0xff) to prevent loops
            meta mark 0xff accept
            # FakeIPv4 range only exists inside concord TPROXY; never let bypass marks/groups skip TPROXY for it
            ip daddr 198.18.0.0/15 meta l4proto { tcp, udp } meta mark set 0x1 accept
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
          description = "TPROXY listening port (must match tproxy-port in the YAML config)";
        };
      };

      config = lib.mkIf cfg.enable (
        let
          useKix = cfg.secretName != null;
          resolvedConfig = if useKix then config.kix.secrets.${cfg.secretName}.path else cfg.configFile;
        in
        {
          assertions = [
            {
              assertion = !(config.services.sing-box.enable or false);
              message = "services.concord and services.sing-box cannot both be enabled (both bind TPROXY port ${toString cfg.tproxyPort}).";
            }
          ];

          kix.secrets = lib.mkIf useKix {
            ${cfg.secretName} = {
              owner = "concord";
              group = "concord";
              mode = "0440";
            };
          };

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

          systemd.services.concord = {
            description = "concord transparent proxy";
            unitConfig.ConditionPathExists = resolvedConfig;
            after = [ "network.target" ];
            wantedBy = [ "multi-user.target" ];
            serviceConfig = {
              User = "concord";
              Group = "concord";
              ExecStartPre = [
                "+-${pkgs.nftables}/bin/nft delete table inet concord"
                "+${pkgs.nftables}/bin/nft -f ${concordNft}"
              ];
              ExecStart = "${lib.getExe cfg.package} run -c ${resolvedConfig} -d /var/lib/concord";
              ExecStopPost = [
                "+-${pkgs.nftables}/bin/nft delete table inet concord"
              ];
              Restart = "always";
              RestartSec = "3s";
              TimeoutStopSec = "5s";
              StateDirectory = "concord";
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
        }
      );
    };
}
