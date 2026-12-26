{ self, config, ... }:
let
  wg = config.island.wireguard.kumoExit;
in
{
  hosts.chest = {
    system = "x86_64-linux";
    stateVersion = "25.11";
    module =
      { config, ... }:
      {
        imports = with self.modules.nixos; [
          vps
          tailscale
          shell
          disko
          sing-box-server
          concord-server
        ];

        # Critical IPv4 exit for kumo: verify WireGuard reachability before promoting to boot.
        my.autoDeploy = {
          pollInterval = "5min";
          healthCheck = ''
            systemctl is-active --quiet sing-box-server
            systemctl is-active --quiet concord-server
            ip link show wg0 >/dev/null
            ping -c 2 -W 3 10.99.0.2 >/dev/null
          '';
        };

        disko.layout.device = "/dev/nvme0n1";

        users.users.parfait = {
          isNormalUser = true;
          extraGroups = [ "wheel" ];
          openssh.authorizedKeys.keys = [
            "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIH19dnVW2sgzVKFIbeMRp3HfS564o5wzlp7YblJcEhbU ed25519 256-20260821"
          ];
        };

        services.sing-box-server = {
          enable = true;
          secretName = "chest-sing-box";
        };

        services.concord-server = {
          enable = true;
          secretName = "chest-concord";
        };

        systemd.network.networks."10-eth0" = {
          address = [ "${wg.server.endpointV6}/128" ];
        };

        kix.secrets.chest-wg.materialize = true;
        networking.wireguard.interfaces.wg0 = {
          ips = [ "${wg.server.ip}/24" ];
          listenPort = wg.port;
          privateKeyFile = config.kix.secrets.chest-wg.path;
          peers = [
            {
              publicKey = wg.client.publicKey;
              allowedIPs = [ "${wg.client.ip}/32" ];
            }
          ];
        };

        # IPv4 exit for the IPv6-only kumo: WireGuard over IPv6, masqueraded
        # onto the Lightsail address.
        boot.kernel.sysctl = {
          "net.ipv4.conf.all.forwarding" = 1;
          "net.ipv6.conf.all.forwarding" = 1;
        };

        networking.nftables.filter = {
          trustedInterfaces = [
            "tailscale0"
            "wg0"
          ];
          allowedTCPPorts = [
            22
            443
            8388
          ];
          allowedUDPPorts = [
            443
            8388
            51820
          ];
          extraForwardRules = ''
            iifname "wg0" oifname "eth0" accept
            iifname "eth0" oifname "wg0" ct state { established, related } accept
          '';
        };

        networking.nftables.tables.nat = {
          family = "ip";
          content = ''
            chain postrouting {
              type nat hook postrouting priority srcnat; policy accept;

              iifname "wg0" oifname "eth0" masquerade
            }
          '';
        };
      };
  };
}
