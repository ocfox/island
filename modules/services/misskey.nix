{ config, ... }:
let
  island = config.island;
in
{
  flake.modules.nixos.misskey =
    {
      config,
      lib,
      ...
    }:
    let
      cfg = config.services.misskey;
      domain = lib.removeSuffix "/" (
        lib.removePrefix "https://" (lib.removePrefix "http://" cfg.settings.url)
      );
    in
    {
      meta.maintainers = [ "ocfox" ];

      config = lib.mkIf cfg.enable {
        my.ingress = {
          certs.${domain} = { };
          vhosts.${domain} = {
            useCert = domain;
            extraConfig = ''
              # Preserve legacy RSS feed links pointing at ocfox.me/feed.xml
              handle /feed.xml {
                redir https://${island.domains.primary}/feed.xml permanent
              }

              reverse_proxy 127.0.0.1:${toString cfg.settings.port}

              header /* {
                Strict-Transport-Security "max-age=31536000;"
              }
            '';
          };
        };
      };
    };
}
