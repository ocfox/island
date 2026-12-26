{ self, config, ... }:
let
  island = config.island;
  wg = island.wireguard.kumoExit;
in
{
  hosts.kumo = {
    system = "x86_64-linux";
    stateVersion = "25.11";
    module =
      { config, lib, ... }:
      {
        imports = (
          with self.modules.nixos; [
            vps
            tailscale
            shell
            disko
            ingress
            memos
            vaultwarden
            mastodon
            monitoring
            ntfy
            sub-relay
            xmpp
          ]
        ) ++ [ ./_backup.nix ];

        # Verify wg0 and core stateful services before promoting to boot.
        my.autoDeploy.healthCheck = ''
          ip link show wg0 >/dev/null
          for svc in caddy postgresql vaultwarden memos mastodon-web ntfy-sh prosody; do
            systemctl is-active --quiet "$svc"
          done
        '';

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
          trustedInterfaces = [
            "tailscale0"
            "wg0"
          ];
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

        # The DC gives no IPv4 at all, so it comes from chest over WireGuard:
        # the tunnel itself rides IPv6, and 0.0.0.0/0 inside it is the only
        # IPv4 route this host has.
        kix.secrets.kumo-wg.materialize = true;
        networking.wireguard.interfaces.wg0 = {
          ips = [ "${wg.client.ip}/24" ];
          privateKeyFile = config.kix.secrets.kumo-wg.path;
          peers = [
            {
              publicKey = wg.server.publicKey;
              allowedIPs = [ "0.0.0.0/0" ];
              endpoint = "[${wg.server.endpointV6}]:${toString wg.port}";
              persistentKeepalive = 25;
            }
          ];
        };

        my.ingress = {
          enable = true;
          wildcards = [ island.domains.primary ];
        };



        services.sub-relay.enable = true;
        services.ntfy.enable = true;
        services.vaultwarden.enable = true;
        services.memos.enable = true;
        services.xmpp.enable = true;
        services.mastodon = {
          enable = true;
          localDomain = island.domains.social;
          configureNginx = false;
          streamingProcesses = 1;
          smtp = {
            authenticate = true;
            host = "smtp.migadu.com";
            port = 587;
            user = "mastodon@${island.domains.social}";
            fromAddress = "mastodon@${island.domains.social}";
            passwordFile = config.kix.secrets.mastodon-smtp.path;
          };
          extraConfig.WEB_DOMAIN = "mastodon.${island.domains.social}";
          extraConfig.SINGLE_USER_MODE = "true";
        };

        services.monitoring-stack.enable = true;

        # Crash alerts to ntfy for critical system services
        systemd.services =
          lib.genAttrs [
            "caddy"
            "prosody"
            "postgresql"
            "vaultwarden"
            "memos"
            "mastodon-web"
            "mastodon-sidekiq-all"
            "systemd-networkd"
          ] (_: { onFailure = [ "notify-failure@%p.service" ]; })
          // {
            # Ensure media auto-remove doesn't run during rebuild and waits for redis/postgres
            mastodon-media-auto-remove = {
              after = [
                "redis-mastodon.service"
                "postgresql.service"
              ];
              restartIfChanged = false;
            };
          };
      };
  };
}
