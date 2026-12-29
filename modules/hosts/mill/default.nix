{ self, config, ... }:
let
  mediaDomain = config.island.domains.media;
in
{
  hosts.mill = {
    system = "x86_64-linux";
    stateVersion = "26.11";
    module =
      {
        config,
        lib,
        pkgs,
        ...
      }:
      {
        imports = with self.modules.nixos; [
          vps
          rayfish
          shell
          disko
          ingress
        ];

        services.rayfish.enable = true;

        disko.layout.device = "/dev/vda";

        fileSystems."/data" = {
          device = "/dev/disk/by-uuid/047247c8-a897-42af-ba68-60d169ba8ce2";
          fsType = "ext4";
          options = [
            "defaults"
            "noatime"
          ];
        };

        fileSystems."/downloads" = {
          device = "/data/downloads";
          fsType = "none";
          options = [ "bind" ];
          depends = [ "/data" ];
        };

        networking.nftables.filter = {
          allowedTCPPorts = [
            22
            80
            443
            37057
          ];
          allowedUDPPorts = [
            443
            37057
          ];
        };

        systemd.network.networks."10-eth0" = {
          networkConfig = {
            DHCP = "no";
            IPv6AcceptRA = false;
          };
          address = [ "94.249.150.59/24" "2a12:bec4:1651:104::308/48" ];
          routes = [
            { Gateway = "94.249.150.1"; GatewayOnLink = true; }
            { Gateway = "2a12:bec4:1651::1"; GatewayOnLink = true; }
          ];
        };

        my.ingress = {
          enable = true;
          wildcards = [ mediaDomain ];
          vhosts = {
            "qbit.${mediaDomain}" = {
              useCert = mediaDomain;
              extraConfig = ''
                reverse_proxy 127.0.0.1:8080
              '';
            };
            "dufs.${mediaDomain}" = {
              useCert = mediaDomain;
              extraConfig = ''
                reverse_proxy 127.0.0.1:5000
              '';
            };
            "radio.${mediaDomain}" = {
              useCert = mediaDomain;
              extraConfig = ''
                handle /auth/verify {
                  respond 403
                }
                handle /api/stream/* {
                  reverse_proxy 127.0.0.1:8090 {
                    flush_interval -1
                  }
                }
                handle {
                  encode zstd gzip
                  reverse_proxy 127.0.0.1:8090 {
                    flush_interval -1
                  }
                }
              '';
            };
          };
        };

        users.users.media = {
          isSystemUser = true;
          group = "media";
        };
        users.users.radio = {
          isSystemUser = true;
          group = "radio";
        };
        users.groups.media = { };
        users.groups.radio = { };

        systemd.tmpfiles.rules = [
          "d /data/radio 0750 radio radio -"
          "d /data/radio-buffer 0750 radio radio -"
        ];

        kix.secrets.mill-radio = { };
        systemd.services.radio = {
          description = "Radio (Telegram MTProto-backed M3E music radio + live chat)";
          after = [ "network-online.target" ];
          wants = [ "network-online.target" ];
          wantedBy = [ "multi-user.target" ];
          unitConfig.RequiresMountsFor = [ "/data" ];
          environment = {
            RADIO_LISTEN = "127.0.0.1:8090";
            RADIO_BASE_URL = "https://radio.${mediaDomain}";
            RADIO_DATA_DIR = "/data/radio";
            RADIO_BUFFER_DIR = "/data/radio-buffer";
            RADIO_CACHE_MAX_GB = "100";
            GOMEMLIMIT = "128MiB";
          };
          serviceConfig = {
            User = "radio";
            Group = "radio";
            UMask = "0027";
            EnvironmentFile = config.kix.secrets.mill-radio.path;
            ExecStart = lib.getExe pkgs.local.radio;
            Restart = "always";
            RestartSec = "3s";
            NoNewPrivileges = true;
            PrivateTmp = true;
            ProtectSystem = "strict";
            ProtectHome = true;
            ReadWritePaths = [
              "/data/radio"
              "/data/radio-buffer"
            ];
          };
        };

        systemd.services.tracker-proxy = {
          description = "SOCKS5 proxy via chest for qBittorrent tracker announces";
          after = [ "network-online.target" ];
          wants = [ "network-online.target" ];
          wantedBy = [ "multi-user.target" ];
          kixCredentials."config.json" = "mill-tracker-proxy";
          serviceConfig = {
            ExecStart = "${lib.getExe pkgs.sing-box} run -c %d/config.json";
            Restart = "always";
            RestartSec = "3s";
            DynamicUser = true;
          };
        };

        services.qbittorrent = {
          enable = true;
          user = "media";
          group = "media";
          profileDir = "/data/qbittorrent";
          webuiPort = 8080;
          torrentingPort = 37057;
        };
        systemd.services.qbittorrent = {
          after = [ "tracker-proxy.service" ];
          wants = [ "tracker-proxy.service" ];
          unitConfig.RequiresMountsFor = [
            "/data"
            "/downloads"
          ];
        };

        kix.secrets.mill-dufs = { };
        services.dufs = {
          enable = true;
          user = "media";
          group = "media";
          servePath = "/data/downloads";
          bindAddresses = [ "127.0.0.1" ];
          port = 5000;
          environmentFile = config.kix.secrets.mill-dufs.path;
          settings = {
            allow-search = true;
            allow-archive = true;
          };
        };
        systemd.services.dufs.unitConfig.RequiresMountsFor = [ "/data" ];
      };
  };
}
