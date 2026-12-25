{ config, ... }:
let
  island = config.island;
in
{
  flake.modules.nixos.vaultwarden =
    { config, lib, ... }:
    let
      cfg = config.services.vaultwarden;
      domain = "vault.${island.domains.primary}";
    in
    {
      meta.maintainers = [ "ocfox" ];

      config = lib.mkIf cfg.enable {
        kix.secrets.vault = {
          materialize = true;
          mode = "0640";
        };

        services.vaultwarden = {
          config = {
            ROCKET_ADDRESS = "127.0.0.1";
            ROCKET_PORT = 8000;
            SIGNUPS_ALLOWED = false;
            SMTP_SECURITY = "starttls";
            SMTP_PORT = 587;
            SMTP_HOST = "smtp.migadu.com";
            SMTP_FROM = "vault@${island.domains.primary}";
            SMTP_USERNAME = "vault@${island.domains.primary}";
            DOMAIN = "https://${domain}";
          };
          environmentFile = config.kix.secrets.vault.path;
        };

        my.ingress.vhosts.${domain} = {
          useCert = island.domains.primary;
          extraConfig = ''
            reverse_proxy 127.0.0.1:8000 {
              header_up X-Real-IP {remote_host}
            }
          '';
        };
      };
    };
}
