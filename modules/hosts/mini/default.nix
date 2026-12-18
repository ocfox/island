{ self, ... }:
{
  hosts.mini = {
    system = "x86_64-linux";
    stateVersion = "26.11";
    useBase = false;
    module =
      { ... }:
      {
        imports = with self.modules.nixos; [
          minimal
          vps
          disko
        ];

        disko.layout.device = "/dev/sda";

        boot.loader.limine = {
          biosSupport = true;
          biosDevice = "/dev/sda";
          partitionIndex = 1;
        };

        users = {
          mutableUsers = false;
          users.root = {
            initialHashedPassword = "$6$4HQysWQ6mvyu/mnd$RqL.hhK.t11RrgiIdzHEerR/Nqwk9TVo7nMdPAT0tBnQW39NnwR8mnvIRKtqSQupjdh/zVwzf5KT19.xn4Elf.";
            openssh.authorizedKeys.keyFiles = [ "${self}/secrets/ssh/ib@gallery.pub" ];
          };
        };

        systemd.network.networks."10-eth0" = {
          networkConfig = {
            DHCP = "ipv4";
            IPv6AcceptRA = false;
          };
          address = [ "2a01:4f8:1c18:41d0::1/64" ];
          routes = [
            {
              Gateway = "fe80::1";
              GatewayOnLink = true;
            }
          ];
        };

        networking.nftables.filter.allowedTCPPorts = [ 22 ];
      };
  };
}
