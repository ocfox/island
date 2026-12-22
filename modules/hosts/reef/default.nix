{ self, ... }:
{
  hosts.reef = {
    system = "x86_64-linux";
    stateVersion = "26.11";
    module =
      { ... }:
      {
        imports = with self.modules.nixos; [
          vps
          disko
          concord-server
        ];

        services.concord-server = {
          enable = true;
          secretName = "reef-concord";
        };

        disko.layout.device = "/dev/nvme0n1";

        boot.loader.limine = {
          biosSupport = true;
          biosDevice = "/dev/nvme0n1";
          partitionIndex = 1;
        };

        systemd.network.networks."10-eth0" = {
          address = [ "2406:da18:1a85:4400:bf4:5ee4:68c8:479d/128" ];
        };

        networking.nftables.filter = {
          trustedInterfaces = [ "tailscale0" ];
          allowedTCPPorts = [ 22 ];
          allowedUDPPorts = [ 443 ];
        };
      };
  };
}
