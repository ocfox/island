{ config, ... }:
let
  island = config.island;
in
{
  # Self-hosted Iroh relay server (dual-stack encrypted relay + optional QUIC address discovery).
  flake.modules.nixos.iroh-relay =
    {
      config,
      lib,
      pkgs,
      ...
    }:
    let
      cfg = config.services.iroh-relay;
      useAcme = cfg.acmeDomain != null;
      certFile =
        if useAcme then "/var/lib/acme/${cfg.acmeDomain}/fullchain.pem" else cfg.certFile;
      keyFile =
        if useAcme then "/var/lib/acme/${cfg.acmeDomain}/key.pem" else cfg.keyFile;
      useTls = certFile != null && keyFile != null;
      configData = {
        enable_relay = true;
        http_bind_addr = cfg.httpBindAddr;
        enable_quic_addr_discovery = useTls && cfg.enableQuicAddrDiscovery;
        # Avoid colliding with Rayfish's hardcoded 127.0.0.1:9090 metrics server.
        enable_metrics = true;
        metrics_bind_addr = cfg.metricsBindAddr;
      }
      // lib.optionalAttrs useTls {
        tls = {
          https_bind_addr = cfg.httpsBindAddr;
          quic_bind_addr = cfg.quicBindAddr;
          cert_mode = "Reloading";
          manual_cert_path = certFile;
          manual_key_path = keyFile;
        };
      };
      configFile = (pkgs.formats.toml { }).generate "iroh-relay.toml" configData;
    in
    {
      options.services.iroh-relay = {
        enable = lib.mkEnableOption "self-hosted iroh-relay server";

        package = lib.mkOption {
          type = lib.types.package;
          default = pkgs.iroh-relay;
          description = "iroh-relay package to run.";
        };

        acmeDomain = lib.mkOption {
          type = lib.types.nullOr lib.types.str;
          default = null;
          description = "If set, provision a standalone DNS-01 TLS cert via Cloudflare for direct TLS without Caddy.";
        };

        httpBindAddr = lib.mkOption {
          type = lib.types.str;
          default = "127.0.0.1:3340";
          description = "Plain HTTP listen address (loopback when direct TLS is enabled).";
        };

        metricsBindAddr = lib.mkOption {
          type = lib.types.str;
          default = "127.0.0.1:9092";
          description = "Prometheus metrics listen address (kept off 9090 to avoid Rayfish).";
        };

        httpsBindAddr = lib.mkOption {
          type = lib.types.str;
          default = "[::]:443";
          description = "TLS HTTPS listen address when TLS is enabled.";
        };

        quicBindAddr = lib.mkOption {
          type = lib.types.str;
          default = "[::]:7842";
          description = "QUIC address discovery UDP listen address when TLS is enabled.";
        };

        enableQuicAddrDiscovery = lib.mkOption {
          type = lib.types.bool;
          default = true;
          description = "Enable QUIC address discovery (requires TLS).";
        };

        certFile = lib.mkOption {
          type = lib.types.nullOr lib.types.str;
          default = null;
          description = "Path to TLS fullchain PEM certificate (manual mode when acmeDomain is null).";
        };

        keyFile = lib.mkOption {
          type = lib.types.nullOr lib.types.str;
          default = null;
          description = "Path to TLS private key PEM (manual mode when acmeDomain is null).";
        };

        openFirewall = lib.mkOption {
          type = lib.types.bool;
          default = false;
          description = "Open TLS/QUIC ports in networking.nftables.filter.";
        };
      };

      config = lib.mkIf cfg.enable (
        lib.mkMerge [
          (lib.mkIf useAcme {
            kix.secrets.cf-dns = {
              materialize = true;
              mode = "0640";
            };
            security.acme = {
              acceptTerms = true;
              defaults = {
                email = island.acmeEmail;
                dnsProvider = "cloudflare";
                dnsResolver = "[2606:4700:4700::1111]:53";
                environmentFile = config.kix.secrets.cf-dns.path;
                group = "acme";
              };
              certs.${cfg.acmeDomain} = {
                group = "acme";
              };
            };
          })
          {
            systemd.services.iroh-relay = {
              description = "Iroh relay server";
              after = [ "network-online.target" ]
                ++ lib.optionals useAcme [
                  "acme-selfsigned-${cfg.acmeDomain}.service"
                  "acme-${cfg.acmeDomain}.service"
                ];
              wants = [ "network-online.target" ]
                ++ lib.optional useAcme "acme-selfsigned-${cfg.acmeDomain}.service";
              wantedBy = [ "multi-user.target" ];
              serviceConfig = {
                ExecStart = "${lib.getExe cfg.package} --config-path ${configFile}";
                DynamicUser = true;
                SupplementaryGroups = lib.optional useTls "acme";
                AmbientCapabilities = lib.optional useTls "CAP_NET_BIND_SERVICE";
                CapabilityBoundingSet = lib.optional useTls "CAP_NET_BIND_SERVICE";
                StateDirectory = "iroh-relay";
                Restart = "always";
                RestartSec = "3s";
              };
            };

            networking.nftables.filter = lib.mkIf (cfg.openFirewall && useTls) {
              allowedTCPPorts = [ (lib.toInt (lib.last (lib.splitString ":" cfg.httpsBindAddr))) ];
              allowedUDPPorts = lib.optional cfg.enableQuicAddrDiscovery (
                lib.toInt (lib.last (lib.splitString ":" cfg.quicBindAddr))
              );
            };
          }
        ]
      );
    };
}
