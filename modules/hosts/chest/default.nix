{ self, config, lib, ... }:
let
  wg = lib.findFirst (e: e.server.host == "chest") (throw "chest exit missing in topology")
    config.island.wireguard.kumoExits;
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
          rayfish
          shell
          disko
          sing-box-server
          concord-server
        ];

        services.rayfish.enable = true;
        services.deploy-target.healthCheck = ''
          systemctl is-active --quiet sing-box-server
          systemctl is-active --quiet concord-server
          ip link show wg0 >/dev/null
        '';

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

        kix.secrets.${wg.server.secretName}.materialize = true;
        networking.wireguard.interfaces.${wg.iface} = {
          ips = [ "${wg.server.ip}/24" ];
          listenPort = wg.port;
          privateKeyFile = config.kix.secrets.${wg.server.secretName}.path;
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
          trustedInterfaces = [ wg.iface ];
          allowedTCPPorts = [
            22
            443
            8388
          ];
          allowedUDPPorts = [
            443
            8388
            wg.port
          ];
          extraForwardRules = ''
            iifname "${wg.iface}" oifname "eth0" accept
            iifname "eth0" oifname "${wg.iface}" ct state { established, related } accept
          '';
        };

        networking.nftables.tables.nat = {
          family = "ip";
          content = ''
            chain postrouting {
              type nat hook postrouting priority srcnat; policy accept;

              iifname "${wg.iface}" oifname "eth0" masquerade
            }
          '';
        };
      };
  };
}
