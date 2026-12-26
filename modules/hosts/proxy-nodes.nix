{ self, ... }:
let
  mkProxyNode =
    {
      name,
      ipv6,
      stateVersion ? "26.11",
      device ? "/dev/nvme0n1",
      pollInterval ? "10min",
    }:
    {
      system = "x86_64-linux";
      inherit stateVersion;
      module = {
        imports = with self.modules.nixos; [
          vps
          tailscale
          shell
          disko
          concord-server
        ];

        my.autoDeploy = {
          inherit pollInterval;
          healthCheck = ''
            systemctl is-active --quiet concord-server
          '';
        };

        services.concord-server = {
          enable = true;
          secretName = "${name}-concord";
        };

        disko.layout.device = device;

        systemd.network.networks."10-eth0" = {
          address = [ ipv6 ];
        };

        networking.nftables.filter = {
          trustedInterfaces = [ "tailscale0" ];
          allowedTCPPorts = [ 22 ];
          allowedUDPPorts = [ 443 ];
        };
      };
    };
in
{
  hosts = {
    kiri = mkProxyNode {
      name = "kiri";
      ipv6 = "2406:da14:1df9:1600:6093:cdb3:6cc5:86b1/128";
      # Canary proxy node: polls before moss/reef/wren.
      pollInterval = "2min";
    };
    moss = mkProxyNode {
      name = "moss";
      ipv6 = "2406:da12:76e:3b00:fb99:f08c:1671:c046/128";
    };
    reef = mkProxyNode {
      name = "reef";
      ipv6 = "2406:da18:1a85:4400:bf4:5ee4:68c8:479d/128";
    };
  };
}
