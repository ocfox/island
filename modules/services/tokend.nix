{ ... }:
{
  flake.modules.nixos.tokend =
    {
      config,
      lib,
      pkgs,
      ...
    }:
    let
      cfg = config.services.tokend;
    in
    {
      meta.maintainers = [ "ocfox" ];

      options.services.tokend = {
        enable = lib.mkEnableOption "tokend personal AI token usage exporter";

        package = lib.mkPackageOption pkgs.local "tokend" { };

        endpoint = lib.mkOption {
          type = lib.types.str;
          default = "https://s4r.in/api/tokens";
          description = "HTTP POST endpoint to push token usage metrics to";
        };

        intervalSeconds = lib.mkOption {
          type = lib.types.int;
          default = 300;
          description = "Timer interval in seconds";
        };

        secretFile = lib.mkOption {
          type = lib.types.nullOr (lib.types.either lib.types.path lib.types.str);
          default = null;
          description = ''
            File holding the Bearer authentication secret.
            Leave null if endpoint does not require authentication.
          '';
        };
      };

      config = lib.mkIf cfg.enable {
        environment.systemPackages = [ cfg.package ];

        systemd.user.services.tokend = {
          description = "Personal AI token usage exporter (oneshot)";

          serviceConfig = {
            Type = "oneshot";
            ExecStart = lib.escapeShellArgs (
              [
                (lib.getExe cfg.package)
                "-once"
                "-endpoint"
                cfg.endpoint
              ]
              ++ lib.optionals (cfg.secretFile != null) [
                "-secret-file"
                (toString cfg.secretFile)
              ]
            );
          };
        };

        systemd.user.timers.tokend = {
          description = "Periodic timer for tokend token usage exporter";
          wantedBy = [ "timers.target" ];

          timerConfig = {
            OnBootSec = "2m";
            OnUnitActiveSec = "${toString cfg.intervalSeconds}s";
            Persistent = true;
          };
        };
      };
    };
}
