{ ... }:
{
  flake.modules.nixos.lived =
    {
      config,
      lib,
      pkgs,
      ...
    }:
    let
      cfg = config.services.lived;
    in
    {
      meta.maintainers = [ "ocfox" ];

      options.services.lived = {
        enable = lib.mkEnableOption "lived desktop presence, Spotify MPRIS, and activity metrics daemon";

        package = lib.mkPackageOption pkgs.local "lived" { };

        endpoint = lib.mkOption {
          type = lib.types.str;
          default = "wss://live.s4r.in/presence/push";
          description = "WebSocket endpoint to stream live presence and Spotify state to";
        };

        idleTimeoutSeconds = lib.mkOption {
          type = lib.types.int;
          default = 300;
          description = "Wayland input idle timeout in seconds before marking presence status as idle";
        };

        activityIdleTimeoutMs = lib.mkOption {
          type = lib.types.int;
          default = 30000;
          description = "Wayland input idle timeout in milliseconds before marking activity metrics as idle (0 disables)";
        };

        metricsAddr = lib.mkOption {
          type = lib.types.str;
          default = "";
          description = "HTTP address to serve /health, /current, and /metrics (empty disables; bracket IPv6 addresses)";
        };

        secretFile = lib.mkOption {
          type = lib.types.nullOr (lib.types.either lib.types.path lib.types.str);
          default = null;
          description = ''
            File holding the Bearer authentication secret.
          '';
        };
      };

      config = lib.mkIf cfg.enable {
        environment.systemPackages = [ cfg.package ];

        systemd.user.services.lived = {
          description = "Personal desktop presence, Spotify MPRIS, and activity metrics daemon";
          after = [ "graphical-session.target" ];
          partOf = [ "graphical-session.target" ];
          wantedBy = [ "graphical-session.target" ];

          serviceConfig = {
            Type = "simple";
            ExecStart = lib.escapeShellArgs (
              [
                (lib.getExe cfg.package)
                "-endpoint"
                cfg.endpoint
                "-idle-timeout"
                (toString cfg.idleTimeoutSeconds)
                "-activity-idle-ms"
                (toString cfg.activityIdleTimeoutMs)
              ]
              ++ lib.optionals (cfg.metricsAddr != "") [
                "-metrics-addr"
                cfg.metricsAddr
              ]
              ++ lib.optionals (cfg.secretFile != null) [
                "-secret-file"
                (toString cfg.secretFile)
              ]
            );
            Restart = "always";
            RestartSec = 5;
          };
        };
      };
    };
}
