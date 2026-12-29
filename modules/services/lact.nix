{
  flake.modules.nixos.lact =
    {
      config,
      pkgs,
      lib,
      ...
    }:
    {
      meta.maintainers = [ "ocfox" ];

      config = lib.mkIf config.services.lact.enable {
        services.lact.package = pkgs.local.lact;
        systemd.services.lactd.serviceConfig.StateDirectory = "lact";
      };
    };
}
