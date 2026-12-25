{ ... }:
{
  flake.modules.nixos.mastodon =
    {
      config,
      lib,
      pkgs,
      ...
    }:
    let
      cfg = config.services.mastodon;
      domain = cfg.extraConfig.WEB_DOMAIN or cfg.localDomain;
      googleSansFlexRoundedWoff2 = pkgs.fetchurl {
        url = "https://fonts.gstatic.com/s/googlesansflex/v28/t5tQIQcYNIWbFgDgAAzZ34auoVyXkJCOvoOmPWNbN5iNspu1x5tKByN2l9sI40swNJwakXdYAZzz0jbnDYatsQ.woff2";
        hash = "sha256-UcyREo10NjA/KCN7rKDNFqYR3+lNifZ2DArQu7B0/1E=";
      };
      customFontsDir = pkgs.runCommandLocal "mastodon-custom-fonts" { } ''
        mkdir -p "$out"
        cp ${googleSansFlexRoundedWoff2} "$out/GoogleSansFlexRounded.woff2"
      '';
    in
    {
      meta.maintainers = [ "ocfox" ];

      config = lib.mkIf cfg.enable {
        kix.secrets.mastodon-smtp = {
          materialize = true;
          mode = "0400";
          owner = "mastodon";
        };

        security.acme.certs.${domain} = {
          dnsProvider = "cloudflare";
          environmentFile = config.kix.secrets.cf-dns.path;
          group = "mastodon";
        };

        services.caddy.virtualHosts.${domain} = {
          useACMEHost = domain;
          extraConfig = ''
            handle_path /system/* {
              file_server * {
                root /var/lib/mastodon/public-system
              }
            }

            handle_path /custom-fonts/* {
              file_server * {
                root ${customFontsDir}
              }
            }

            handle /api/v1/streaming/* {
              reverse_proxy unix//run/mastodon-streaming/streaming-1.socket
            }

            route * {
              file_server * {
                root ${pkgs.mastodon}/public
                pass_thru
              }
              reverse_proxy * unix//run/mastodon-web/web.socket
            }

            handle_errors {
              root * ${pkgs.mastodon}/public
              rewrite 500.html
              file_server
            }

            encode gzip

            header /* {
              Strict-Transport-Security "max-age=31536000;"
            }
            header /emoji/* Cache-Control "public, max-age=31536000, immutable"
            header /packs/* Cache-Control "public, max-age=31536000, immutable"
            header /custom-fonts/* Cache-Control "public, max-age=31536000, immutable"
            header /system/accounts/avatars/* Cache-Control "public, max-age=31536000, immutable"
            header /system/media_attachments/files/* Cache-Control "public, max-age=31536000, immutable"
          '';
        };

        users.users.caddy.extraGroups = [ "mastodon" ];
      };
    };
}
