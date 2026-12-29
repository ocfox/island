{ config, ... }:
let
  island = config.island;
in
{
  # Minimal push deploy over the Rayfish mesh:
  # - `deploy-target` (all hosts except mini): tiny Go stdlib daemon (`deployd`)
  #   listening on each node's rayfish0 IPv6 (or 127.0.0.1 on kumo), verifying
  #   HMAC-SHA256 with `deploy-token` and applying pre-built Cachix store paths.
  # - `deploy-proxy` (kumo only): pure Caddy path routing at `deploy.s4r.in/<host>`
  #   so IPv4-only GitHub Actions runners orchestrate rollout directly.
  flake.modules.nixos.deploy-target =
    {
      config,
      options,
      lib,
      pkgs,
      ...
    }:
    let
      cfg = config.services.deploy-target;
      host = config.networking.hostName;
      meshIp = island.mesh.hosts.${host} or null;
      kumoIp = island.mesh.hosts.kumo or null;
      bindAddr = if cfg.loopback then "127.0.0.1:${toString cfg.port}" else "[${meshIp}]:${toString cfg.port}";
    in
    {
      options.services.deploy-target = {
        enable = lib.mkEnableOption "minimal HMAC-authenticated push deploy daemon (deployd)";
        port = lib.mkOption {
          type = lib.types.port;
          default = 9443;
          description = "HTTP listen port (mesh IPv6, or loopback when loopback = true).";
        };
        detach = lib.mkOption {
          type = lib.types.bool;
          default = false;
          description = "Run switch detached via systemd-run and return 202 Accepted immediately.";
        };
        loopback = lib.mkOption {
          type = lib.types.bool;
          default = false;
          description = "Bind 127.0.0.1 instead of the Rayfish mesh IPv6 (used on kumo).";
        };
      };

      config = lib.mkIf (cfg.enable && meshIp != null) (
        lib.mkMerge [
          {
            systemd.services.deployd = {
              description = "Minimal HMAC-authenticated NixOS push deploy daemon";
              after = [ "rayfish.service" ];
              wants = [ "rayfish.service" ];
              wantedBy = [ "multi-user.target" ];
              # Never kill an active deploy mid-switch (same convention as sshd/nix-daemon).
              # Restart `deployd` once after changing `pkgs/deployd/` or this unit.
              restartIfChanged = false;
              stopIfChanged = false;
              kixCredentials."deploy-token" = "deploy-token";
              path = [
                config.nix.package
                config.systemd.package
                pkgs.bash
                pkgs.coreutils
              ];
              environment = {
                DEPLOY_HOST = host;
                DEPLOY_BIND = bindAddr;
                DEPLOY_DETACH = lib.mkIf cfg.detach "1";
              };
              serviceConfig = {
                Type = "simple";
                ExecStart = lib.getExe pkgs.local.deployd;
                Restart = "always";
                RestartSec = "3s";
              };
            };
          }
          (lib.optionalAttrs (options.networking.nftables ? filter && kumoIp != null) {
            networking.nftables.filter.extraInputRules = lib.mkIf (!cfg.loopback) ''
              iifname "ray*" ip6 saddr ${kumoIp} tcp dport ${toString cfg.port} accept
            '';
          })
        ]
      );
    };

  flake.modules.nixos.deploy-proxy =
    {
      config,
      lib,
      ...
    }:
    let
      cfg = config.services.deploy-proxy;
      selfHost = config.networking.hostName;
      routes = lib.concatMapStringsSep "\n" (
        host:
        let
          upstream =
            if host == selfHost then
              "127.0.0.1:${toString cfg.port}"
            else
              "[${island.mesh.hosts.${host}}]:${toString cfg.port}";
        in
        ''
          handle_path /${host} {
            reverse_proxy ${upstream} {
              transport http {
                dial_timeout 15s
              }
            }
          }
        ''
      ) (builtins.attrNames island.mesh.hosts);
    in
    {
      options.services.deploy-proxy = {
        enable = lib.mkEnableOption "Caddy path-based deploy proxy at deploy.<domain>/<host>";
        domain = lib.mkOption {
          type = lib.types.str;
          default = "deploy.${island.domains.primary}";
          description = "Public domain (Cloudflare orange-cloud AAAA for IPv4 GitHub Actions runners).";
        };
        port = lib.mkOption {
          type = lib.types.port;
          default = 9443;
          description = "Target deployd port on each node.";
        };
      };

      config = lib.mkIf cfg.enable {
        my.ingress.vhosts.${cfg.domain} = {
          useCert = island.domains.primary;
          extraConfig = routes;
        };
      };
    };
}
