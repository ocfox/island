{ config, ... }:
let
  island = config.island;
in
{
  flake.modules.nixos.monitoring =
    {
      config,
      pkgs,
      lib,
      ...
    }:
    let
      cfg = config.services.monitoring-stack;
      domain = "g.${island.domains.primary}";
    in
    {
      meta.maintainers = [ "ocfox" ];

      options.services.monitoring-stack = {
        enable = lib.mkEnableOption "monitoring stack (VictoriaMetrics + Grafana + exporters)";
      };

      config = lib.mkIf cfg.enable {
        kix.secrets.grafana-admin = {
          materialize = true;
          owner = "grafana";
        };

        services.victoriametrics = {
          enable = true;
          listenAddress = "127.0.0.1:9090";
          retentionPeriod = "60d";
          prometheusConfig.scrape_configs = [
            {
              job_name = "node";
              static_configs = [ { targets = [ "127.0.0.1:9100" ]; } ];
            }
            {
              job_name = "systemd";
              static_configs = [ { targets = [ "127.0.0.1:9558" ]; } ];
            }
            {
              job_name = "postgres";
              static_configs = [ { targets = [ "127.0.0.1:9187" ]; } ];
            }
            {
              job_name = "caddy";
              static_configs = [ { targets = [ "127.0.0.1:2019" ]; } ];
            }
            {
              job_name = "aqua";
              static_configs = [ { targets = [ "${island.tailscale.gallery}:8765" ]; } ];
              metrics_path = "/metrics";
            }
          ];
        };

        services.postgresql.settings = {
          shared_preload_libraries = "pg_stat_statements";
        };

        services.prometheus.exporters = {
          node = {
            enable = true;
            listenAddress = "127.0.0.1";
          };
          systemd = {
            enable = true;
            listenAddress = "127.0.0.1";
          };
          postgres = {
            enable = true;
            listenAddress = "127.0.0.1";
            runAsLocalSuperUser = true;
          };
        };

        services.caddy.globalConfig = lib.mkAfter "metrics";

        services.grafana = {
          enable = true;
          settings = {
            server = {
              http_addr = "127.0.0.1";
              http_port = 3000;
              domain = domain;
              root_url = "https://${domain}/";
            };
            security.secret_key = "$__file{/run/credentials/grafana.service/secret-key}";
            feature_toggles.dashboardNewLayouts = true;
          };
          provision.datasources.settings = {
            prune = true;
            datasources = [
              {
                name = "VictoriaMetrics";
                uid = "VictoriaMetrics";
                type = "prometheus";
                url = "http://127.0.0.1:9090";
                isDefault = true;
              }
            ];
          };
          provision.dashboards.settings.providers = [
            {
              name = "Aqua";
              type = "file";
              updateIntervalSeconds = 30;
              allowUiUpdates = false;
              options.path = pkgs.runCommandLocal "aqua-dashboards" { } ''
                mkdir $out
                cp ${./aqua-dashboard.json} $out/aqua.json
              '';
            }
          ];
        };

        systemd.services.grafana = {
          kixCredentials."secret-key" = "grafana-secret-key";
          serviceConfig.EnvironmentFile = config.kix.secrets.grafana-admin.path;
        };

        my.ingress.vhosts.${domain} = {
          useCert = island.domains.primary;
          extraConfig = ''
            reverse_proxy 127.0.0.1:3000
          '';
        };
      };
    };
}
