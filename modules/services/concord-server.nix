{ ... }:
{
  flake.modules.nixos.concord-server =
    {
      config,
      lib,
      pkgs,
      ...
    }:
    let
      cfg = config.services.concord-server;
    in
    {
      options.services.concord-server = {
        enable = lib.mkEnableOption "concord proxy server";
        package = lib.mkOption {
          type = lib.types.package;
          default = pkgs.local.concord;
          description = "Concord package to run";
        };
        secretName = lib.mkOption {
          type = lib.types.str;
          description = "Name of the kix secret containing the Concord server YAML configuration";
        };
      };

      config = lib.mkIf cfg.enable {
        kix.secrets.${cfg.secretName} = { };

        systemd.services.concord-server = {
          description = "concord proxy server";
          after = [ "network.target" ];
          wantedBy = [ "multi-user.target" ];
          serviceConfig = {
            DynamicUser = true;
            LoadCredential = "config.yaml:${config.kix.secrets.${cfg.secretName}.path}";
            ExecStart = "${lib.getExe cfg.package} run -c %d/config.yaml -d /var/lib/concord-server";
            StateDirectory = "concord-server";
            Restart = "always";
            RestartSec = "3s";
            LimitNOFILE = 1048576;
            AmbientCapabilities = [ "CAP_NET_BIND_SERVICE" ];
            CapabilityBoundingSet = [ "CAP_NET_BIND_SERVICE" ];
          };
        };
      };
    };
}
