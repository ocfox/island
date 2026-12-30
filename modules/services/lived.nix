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
        enable = lib.mkEnableOption "minimal Wayland idle, swaylock, and Spotify MPRIS presence daemon";

        package = lib.mkPackageOption pkgs.local "lived" { };

        endpoint = lib.mkOption {
          type = lib.types.str;
          default = "wss://live.s4r.in/presence/push";
          description = "WebSocket endpoint to stream live presence and Spotify state to";
        };

        idleTimeoutSeconds = lib.mkOption {
          type = lib.types.int;
          default = 300;
          description = "Wayland input idle timeout in seconds before marking status as idle";
        };

        secretFile = lib.mkOption {
          type = lib.types.nullOr (lib.types.either lib.types.path lib.types.str);
          default = null;
          description = "File holding the Bearer authentication secret.";
        };
      };

      config = lib.mkIf cfg.enable {
        environment.systemPackages = [ cfg.package ];

        systemd.user.services.lived = {
          description = "Minimal desktop presence and Spotify MPRIS daemon";
          after = [ "graphical-session.target" ];
          partOf = [ "graphical-session.target" ];
          wantedBy = [ "graphical-session.target" ];

          serviceConfig = {
            Type = "simple";
            MemoryTHP = "disable";
            ExecStart = lib.escapeShellArgs (
              [
                (lib.getExe cfg.package)
                "-endpoint"
                cfg.endpoint
                "-idle-timeout"
                (toString cfg.idleTimeoutSeconds)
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
