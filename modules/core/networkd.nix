{
  flake.modules.nixos.networkd = {
    networking.dhcpcd.enable = false;
    networking.useNetworkd = true;

    systemd.network = {
      enable = true;
      wait-online.anyInterface = true;
      networks."20-wired" = {
        matchConfig.Name = "en*";
        networkConfig.DHCP = "yes";
        linkConfig.RequiredForOnline = "no";
      };
    };
  };
}
