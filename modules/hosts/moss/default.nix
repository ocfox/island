{ self, ... }:
{
  hosts.moss = {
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
          secretName = "moss-concord";
        };

        disko.layout.device = "/dev/nvme0n1";

        boot.loader.limine = {
          biosSupport = true;
          biosDevice = "/dev/nvme0n1";
          partitionIndex = 1;
        };

        systemd.network.networks."10-eth0" = {
          address = [ "2406:da12:76e:3b00:fb99:f08c:1671:c046/128" ];
        };

        networking.nftables.filter = {
          trustedInterfaces = [ "tailscale0" ];
          allowedTCPPorts = [ 22 ];
          allowedUDPPorts = [ 443 ];
        };
      };
  };
}
