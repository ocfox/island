{ self, ... }:
{
  hosts.wren = {
    system = "x86_64-linux";
    stateVersion = "26.11";
    module =
      { ... }:
      {
        imports = with self.modules.nixos; [
          vps
          tailscale
          shell
          disko
          sing-box-server
        ];

        my.autoDeploy.healthCheck = ''
          systemctl is-active --quiet sing-box-server
        '';

        services.sing-box-server = {
          enable = true;
          secretName = "wren-sing-box";
        };

        disko.layout.device = "/dev/vda";

        systemd.network.networks."10-eth0" = {
          networkConfig = {
            DHCP = "no";
            IPv6AcceptRA = false;
          };
          address = [ "189.105.112.130/24" ];
          routes = [
            {
              Gateway = "189.105.112.254";
              GatewayOnLink = true;
            }
          ];
        };

        networking.nftables.filter = {
          trustedInterfaces = [ "tailscale0" ];
          allowedTCPPorts = [
            22
            443
          ];
        };
      };
  };
}
