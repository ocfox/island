{ ... }:
{
  # Rayfish: serverless P2P mesh VPN powered by Iroh (QUIC + Ed25519 identity IPv6 + .ray Magic DNS).
  # Uses fwmark 0x80000/0xff0000, already bypassed by concord.nix TPROXY rules.
  #
  # One-time node setup (persisted in /var/lib/rayfish/config/settings.toml; restart
  # `rayfish` once after changing restart-only keys such as `relay`, `mesh-offload`,
  # or `tcp-congestion`):
  #   sudo ray set-operator --system ib
  #   sudo ray config set --system dns partial
  #   sudo ray config set --system mesh-offload on
  #   sudo ray config set --system tcp-congestion bbr
  #   sudo ray config set --system auto-update off
  #   sudo ray config set --system --replace relay https://iroh-moss.s4r.in,https://iroh-reef.s4r.in
  #   sudo systemctl restart rayfish
  flake.modules.nixos.rayfish =
    {
      config,
      options,
      lib,
      pkgs,
      ...
    }:
    let
      cfg = config.services.rayfish;
      ray = lib.getExe cfg.package;
    in
    {
      options.services.rayfish = {
        enable = lib.mkEnableOption "Rayfish P2P mesh VPN daemon (Iroh-powered)";
        package = lib.mkOption {
          type = lib.types.package;
          default = pkgs.rayfish;
          description = "Rayfish package to run.";
        };
      };

      config = lib.mkIf cfg.enable (
        lib.mkMerge [
          {
            environment.systemPackages = [ cfg.package ];

            systemd.services.rayfish = {
              description = "Rayfish P2P Mesh VPN Daemon";
              after = [ "network-online.target" ];
              wants = [ "network-online.target" ];
              wantedBy = [ "multi-user.target" ];
              serviceConfig = {
                Type = "simple";
                StateDirectory = "rayfish";
                RuntimeDirectory = "rayfish";
                Environment = [
                  "HOME=/var/lib/rayfish"
                  "RAYFISH_CONFIG_DIR=/var/lib/rayfish/config"
                ];
                ExecStart = "${ray} daemon --system";
                ExecStopPost = "-${ray} daemon --cleanup --system";
                Restart = "always";
                RestartSec = "3s";
              };
            };
          }
          (lib.optionalAttrs (options.networking.nftables ? filter) {
            networking.nftables.filter.allowedUDPPorts = [ 41383 ];
          })
        ]
      );
    };
}
