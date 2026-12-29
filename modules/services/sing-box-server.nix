{ ... }:
{
  flake.modules.nixos.sing-box-server =
    {
      config,
      lib,
      pkgs,
      ...
    }:
    let
      cfg = config.services.sing-box-server;
    in
    {
      meta.maintainers = [ "ocfox" ];

      options.services.sing-box-server = {
        enable = lib.mkEnableOption "sing-box server";
        secretName = lib.mkOption {
          type = lib.types.str;
          description = "Name of the kix secret containing the sing-box configuration JSON";
        };
      };

      config = lib.mkIf cfg.enable {
        systemd.services.sing-box-server = {
          description = "sing-box server";
          after = [ "network.target" ];
          wantedBy = [ "multi-user.target" ];
          kixCredentials."config.json" = cfg.secretName;
          serviceConfig = {
            DynamicUser = true;
            ExecStart = "${lib.getExe pkgs.sing-box} run -c %d/config.json";
            StateDirectory = "sing-box-server";
            Restart = "always";
            RestartSec = "3s";
            LimitNOFILE = 1048576;
            AmbientCapabilities = [
              "CAP_NET_ADMIN"
              "CAP_NET_BIND_SERVICE"
            ];
            CapabilityBoundingSet = [
              "CAP_NET_ADMIN"
              "CAP_NET_BIND_SERVICE"
            ];
          };
        };
      };
    };
}
