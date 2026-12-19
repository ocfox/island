{ self, ... }:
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
          disko
        ];

        disko.layout.device = "/dev/vda";

        boot.loader.limine = {
          biosSupport = true;
          biosDevice = "/dev/vda";
          partitionIndex = 1;
        };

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
          trustedInterfaces = [ "tailscale0" ];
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

        kix.secrets.cf-dns.mode = "640";
        security.acme = {
          acceptTerms = true;
          defaults.email = "civet@ocfox.me";
          certs."qbit.wren.asia" = {
            dnsProvider = "cloudflare";
            environmentFile = config.kix.secrets.cf-dns.path;
            group = "caddy";
          };
          certs."dufs.wren.asia" = {
            dnsProvider = "cloudflare";
            environmentFile = config.kix.secrets.cf-dns.path;
            group = "caddy";
          };
        };

        services.caddy = {
          enable = true;
          virtualHosts."qbit.wren.asia" = {
            useACMEHost = "qbit.wren.asia";
            extraConfig = ''
              reverse_proxy 127.0.0.1:8080
            '';
          };
          virtualHosts."dufs.wren.asia" = {
            useACMEHost = "dufs.wren.asia";
            extraConfig = ''
              reverse_proxy 127.0.0.1:5000
            '';
          };
        };
        users.users.caddy.extraGroups = [ "acme" ];

        users.users.media = {
          isSystemUser = true;
          group = "media";
        };
        users.groups.media = { };

        kix.secrets.mill-tracker-proxy = { };
        systemd.services.tracker-proxy = {
          description = "SOCKS5 proxy via chest for qBittorrent tracker announces";
          after = [
            "network-online.target"
            "kix-activate.service"
          ];
          wants = [
            "network-online.target"
            "kix-activate.service"
          ];
          wantedBy = [ "multi-user.target" ];
          serviceConfig = {
            LoadCredential = "config.json:${config.kix.secrets.mill-tracker-proxy.path}";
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
