{ self, ... }:
{
  hosts.wren = {
    system = "x86_64-linux";
    stateVersion = "26.11";
    module =
      { ... }:
      {
        kix.hostPubkey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIM34Ztt0vzdw0Cb33laRCAH1FSY8MvD/s3kKJNGFkyZQ root@wren";
        imports = with self.modules.nixos; [
          vps
          disko
          sing-box-server
        ];

        services.sing-box-server = {
          enable = true;
          secretName = "wren-sing-box";
        };

        disko.layout.device = "/dev/vda";

        boot.loader.limine = {
          biosSupport = true;
          biosDevice = "/dev/vda";
          partitionIndex = 1;
        };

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
