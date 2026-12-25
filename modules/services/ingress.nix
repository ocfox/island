{ config, ... }:
let
  island = config.island;
in
{
  flake.modules.nixos.ingress =
    { config, lib, ... }:
    let
      cfg = config.my.ingress;
      wildcardCerts = lib.genAttrs cfg.wildcards (domain: {
        extraDomainNames = [ "*.${domain}" ];
      });
      allCerts = lib.mapAttrs (
        _name: cert:
        cert
        // {
          # Beat Caddy's mkDefault "caddy" (priority 1000) so all consumers share group "acme".
          group = cert.group or "acme";
        }
      ) (wildcardCerts // cfg.certs);
    in
    {
      options.my.ingress = {
        enable = lib.mkEnableOption "Caddy + Cloudflare DNS-01 ACME ingress";

        email = lib.mkOption {
          type = lib.types.str;
          default = island.acmeEmail;
          description = "ACME registration email address.";
        };

        wildcards = lib.mkOption {
          type = lib.types.listOf lib.types.str;
          default = [ ];
          description = "Root domains to issue wildcard certificates (<domain> + *.<domain>) via Cloudflare DNS-01.";
        };

        certs = lib.mkOption {
          type = lib.types.attrsOf lib.types.attrs;
          default = { };
          description = "Extra explicit security.acme.certs entries.";
        };

        vhosts = lib.mkOption {
          type = lib.types.attrsOf (
            lib.types.submodule {
              options = {
                useCert = lib.mkOption {
                  type = lib.types.str;
                  description = "ACME certificate name passed to useACMEHost.";
                };
                extraConfig = lib.mkOption {
                  type = lib.types.lines;
                  description = "Caddy virtual host configuration body.";
                };
              };
            }
          );
          default = { };
          description = "Caddy virtual hosts backed by security.acme certificates.";
        };
      };

      config = lib.mkIf cfg.enable {
        kix.secrets.cf-dns = {
          materialize = true;
          mode = "0640";
        };

        security.acme = {
          acceptTerms = true;
          defaults = {
            email = cfg.email;
            dnsProvider = "cloudflare";
            environmentFile = config.kix.secrets.cf-dns.path;
            group = "acme";
          };
          certs = allCerts;
        };

        services.caddy = {
          enable = true;
          virtualHosts = lib.mapAttrs (_host: v: {
            useACMEHost = v.useCert;
            extraConfig = v.extraConfig;
          }) cfg.vhosts;
        };

        users.users.caddy.extraGroups = [ "acme" ];
      };
    };
}
