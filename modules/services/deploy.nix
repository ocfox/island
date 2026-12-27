{
  self,
  config,
  ...
}:
let
  island = config.island;
  deployPubKey = builtins.replaceStrings [ "\n" ] [ "" ] (
    builtins.readFile (self + "/secrets/ssh/deploy@kumo.pub")
  );
in
{
  # Zero-polling push deployment built on standard NixOS tools:
  # - Target hosts (`deploy-target`): no daemon, no open port, no per-host token.
  #   Each toplevel carries `deploy-rs-activate`; kumo connects over Rayfish SSH
  #   with a restricted ForceCommand key and invokes deploy-rs 1.0.0 `activate`
  #   (`--auto-rollback --magic-rollback`).
  # - Coordinator (`deploy-coordinator`, kumo only): NixOS `services.webhook`
  #   (Go 2.8.3) behind Caddy (`deploy.s4r.in/hook`) with built-in HMAC-SHA256
  #   verification, rolling out pre-built Cachix closures in safe waves.
  #
  # One-time setup:
  #   - `secrets/ssh/deploy@kumo.pub` is committed; private key is sealed in
  #     `secrets/deploy-ssh-key.age` (only for kumo).
  #   - `secrets/deploy-token.age` (only for kumo) must match GitHub Actions
  #     secret `DEPLOY_WEBHOOK_SECRET`.

  flake.modules.nixos.deploy-target =
    {
      config,
      lib,
      pkgs,
      ...
    }:
    let
      cfg = config.services.deploy-target;
      host = config.networking.hostName;
      kumoIp = island.mesh.hosts.kumo or null;
      activateBin = "${pkgs.deploy-rs}/bin/activate";

      deployActivate = pkgs.writeShellScript "deploy-rs-activate" ''
        set -euo pipefail
        sys_dir="$(dirname "$0")"
        if [ "''${DRY_ACTIVATE:-0}" = "1" ]; then
          exec "$sys_dir/bin/switch-to-configuration" dry-activate
        elif [ "''${BOOT:-0}" = "1" ]; then
          exec "$sys_dir/bin/switch-to-configuration" boot
        elif [ "''${TEST:-0}" = "1" ]; then
          exec "$sys_dir/bin/switch-to-configuration" test
        fi
        "$sys_dir/bin/switch-to-configuration" switch
        ${lib.optionalString (cfg.healthCheck != "") ''
          for attempt in $(seq 1 10); do
            if (set -euo pipefail; ${cfg.healthCheck}); then
              exit 0
            fi
            sleep 3
          done
          echo "deploy-rs-activate: health check failed" >&2
          exit 1
        ''}
      '';

      deployCmd = pkgs.writeShellScript "island-deploy-cmd" ''
        set -euo pipefail
        export PATH="${
          lib.makeBinPath [
            config.nix.package
            config.systemd.package
            pkgs.bash
            pkgs.coreutils
            pkgs.iproute2
            pkgs.util-linux
          ]
        }:$PATH"

        read -r action arg _ <<<"''${SSH_ORIGINAL_COMMAND:-}"
        check_target() {
          [[ "$1" =~ ^/nix/store/[0-9a-z]{32}-nixos-system-${host}-[A-Za-z0-9._+-]+$ ]]
        }

        case "$action" in
          deploy)
            check_target "$arg" || { echo "invalid target: $arg" >&2; exit 2; }
            exec 9>/run/island-deploy.lock
            flock -n 9 || { echo "deploy already running" >&2; exit 1; }
            nix-store --realise "$arg" --option max-jobs 0
            exec ${activateBin} activate \
              --auto-rollback --magic-rollback \
              --confirm-timeout ${toString cfg.confirmTimeout} \
              --profile-path /nix/var/nix/profiles/system \
              --temp-path /run/deploy-rs \
              "$arg"
            ;;
          deploy-local)
            check_target "$arg" || { echo "invalid target: $arg" >&2; exit 2; }
            exec systemd-run --unit=island-deploy-self --collect -- \
              bash -c '
                set -euo pipefail
                export PATH="'"$PATH"'"
                exec 9>/run/island-deploy.lock
                flock -n 9
                nix-store --realise "$1" --option max-jobs 0
                exec ${activateBin} activate \
                  --auto-rollback \
                  --confirm-timeout ${toString cfg.confirmTimeout} \
                  --profile-path /nix/var/nix/profiles/system \
                  --temp-path /run/deploy-rs \
                  "$1"
              ' _ "$arg"
            ;;
          confirm)
            shopt -s nullglob
            files=(/run/deploy-rs/deploy-rs-canary-*)
            (( ''${#files[@]} )) || exit 1
            rm -f "''${files[@]}"
            ;;
          *)
            echo "forbidden command" >&2
            exit 2
            ;;
        esac
      '';
    in
    {
      options.services.deploy-target = {
        enable = lib.mkEnableOption "deploy-rs SSH activation target restricted to kumo over Rayfish";
        confirmTimeout = lib.mkOption {
          type = lib.types.int;
          default = 60;
          description = "deploy-rs magic-rollback confirmation timeout in seconds.";
        };
        healthCheck = lib.mkOption {
          type = lib.types.lines;
          default = "";
          description = "Post-switch health check run inside deploy-rs-activate (failure triggers auto-rollback).";
        };
      };

      config = lib.mkIf (cfg.enable && kumoIp != null) {
        system.systemBuilderCommands = ''
          ln -s ${deployActivate} $out/deploy-rs-activate
        '';
        users.users.root.openssh.authorizedKeys.keys = [
          ''from="${kumoIp}",restrict,command="${deployCmd}" ${deployPubKey}''
        ];
      };
    };

  flake.modules.nixos.deploy-coordinator =
    {
      config,
      lib,
      pkgs,
      ...
    }:
    let
      cfg = config.services.deploy-coordinator;
      hostsJson = builtins.toJSON island.mesh.hosts;
      wavesBash = lib.concatMapStringsSep "\n" (w: ''"${lib.concatStringsSep " " w}"'') cfg.waves;
      bestEffortBash = lib.concatStringsSep " " cfg.bestEffortHosts;

      rolloutScript = pkgs.writeShellScript "island-deploy-rollout" ''
        set -uo pipefail
        export PATH="${
          lib.makeBinPath [
            pkgs.coreutils
            pkgs.curl
            pkgs.jq
            pkgs.openssh
            pkgs.util-linux
          ]
        }:$PATH"

        payload="$1"
        exec 9>/run/island-deploy/lock
        flock -n 9 || { echo "rollout already running" >&2; exit 0; }

        rev="$(jq -r '.rev // empty' <<<"$payload")"
        short="''${rev:0:7}"
        [ -n "$rev" ] || { echo "missing rev" >&2; exit 1; }

        key="$CREDENTIALS_DIRECTORY/deploy-ssh-key"
        ssh_opts=(
          -i "$key"
          -o BatchMode=yes
          -o ConnectTimeout=10
          -o StrictHostKeyChecking=accept-new
          -o UserKnownHostsFile=/var/lib/island-deploy/known_hosts
        )
        ntfy="http://127.0.0.1:${toString config.services.ntfy.port}/ci"
        notify() {
          curl -fsS -m 10 -H "Title: $1" -H "Tags: $2" -H "Priority: $3" -d "$4" "$ntfy" >/dev/null || true
        }
        is_best_effort() {
          for b in ${bestEffortBash}; do [ "$b" = "$1" ] && return 0; done
          return 1
        }
        deploy_host() {
          local h="$1" ip target
          ip="$(jq -r --arg h "$h" '.[$h] // empty' <<<'${hostsJson}')"
          target="$(jq -r --arg h "$h" '.hosts[$h] // empty' <<<"$payload")"
          [ -n "$ip" ] && [ -n "$target" ] || return 0

          if [ "$h" = "${config.networking.hostName}" ]; then
            ssh "''${ssh_opts[@]}" "root@$ip" "deploy-local $target"
            return $?
          fi

          local act_pid
          ssh "''${ssh_opts[@]}" "root@$ip" "deploy $target" &
          act_pid=$!
          for _ in $(seq 1 45); do
            ssh "''${ssh_opts[@]}" "root@$ip" "confirm" >/dev/null 2>&1 && break
            kill -0 "$act_pid" 2>/dev/null || break
            sleep 2
          done
          wait "$act_pid"
        }

        waves=(
          ${wavesBash}
        )
        summary=""
        for idx in "''${!waves[@]}"; do
          wave_num=$((idx + 1))
          read -ra targets <<<"''${waves[$idx]}"
          declare -A pids=()
          failed=()
          for h in "''${targets[@]}"; do
            deploy_host "$h" >"/run/island-deploy/$h.log" 2>&1 &
            pids["$h"]=$!
          done
          for h in "''${targets[@]}"; do
            if wait "''${pids[$h]}"; then
              summary+="$h=ok "
            elif is_best_effort "$h"; then
              summary+="$h=skip "
            else
              failed+=("$h")
              summary+="$h=fail "
            fi
          done
          unset pids
          if [ "''${#failed[@]}" -gt 0 ]; then
            notify "deploy: wave $wave_num aborted ($short)" "x" "high" "Failed: ''${failed[*]}; remaining waves cancelled."
            exit 1
          fi
        done

        notify "deploy: fleet switched ($short)" "white_check_mark" "default" "$summary"
      '';

      hookDef = builtins.toJSON {
        id = "hook";
        execute-command = rolloutScript;
        pass-arguments-to-command = [ { source = "entire-payload"; } ];
        response-message = "accepted";
        trigger-rule.match = {
          type = "payload-hmac-sha256";
          secret = ''{{ getenv "DEPLOY_TOKEN" }}'';
          parameter = {
            source = "header";
            name = "X-Island-Signature";
          };
        };
      };

      webhookStart = pkgs.writeShellScript "island-webhook-start" ''
        set -euo pipefail
        export DEPLOY_TOKEN="$(tr -d '\r\n' < "$CREDENTIALS_DIRECTORY/deploy-token")"
        exec ${config.services.webhook.package}/bin/webhook \
          -ip 127.0.0.1 \
          -port ${toString cfg.port} \
          -urlprefix "" \
          -template \
          -verbose \
          -hooks ${pkgs.writeText "island-webhook.json.tmpl" "[${hookDef}]"}
      '';
    in
    {
      options.services.deploy-coordinator = {
        enable = lib.mkEnableOption "services.webhook + deploy-rs push deploy coordinator behind Caddy";
        domain = lib.mkOption {
          type = lib.types.str;
          default = "deploy.${island.domains.primary}";
          description = "Public domain (Cloudflare orange-cloud AAAA for IPv4 GitHub Actions runners).";
        };
        port = lib.mkOption {
          type = lib.types.port;
          default = 9444;
          description = "Loopback webhook listen port behind Caddy.";
        };
        waves = lib.mkOption {
          type = lib.types.listOf (lib.types.listOf lib.types.str);
          default = [
            [ "kiri" ]
            [ "moss" "wren" "mill" "chest" ]
            [ "reef" ]
            [ "gallery" ]
            [ "kumo" ]
          ];
          description = "Ordered canary rollout waves (keeps one relay and one IPv4 exit up).";
        };
        bestEffortHosts = lib.mkOption {
          type = lib.types.listOf lib.types.str;
          default = [ "gallery" ];
          description = "Hosts whose failure/offline state does not abort subsequent waves.";
        };
      };

      config = lib.mkIf cfg.enable {
        services.webhook = {
          enable = true;
          ip = "127.0.0.1";
          port = cfg.port;
          urlPrefix = "";
          hooksTemplated.hook = hookDef;
        };

        systemd.services.webhook = {
          after = [ "rayfish.service" "network-online.target" ];
          wants = [ "rayfish.service" "network-online.target" ];
          kixCredentials = {
            "deploy-token" = "deploy-token";
            "deploy-ssh-key" = "deploy-ssh-key";
          };
          serviceConfig = {
            ExecStart = lib.mkForce webhookStart;
            StateDirectory = "island-deploy";
            RuntimeDirectory = "island-deploy";
          };
        };

        my.ingress.vhosts.${cfg.domain} = {
          useCert = island.domains.primary;
          extraConfig = ''
            reverse_proxy 127.0.0.1:${toString cfg.port}
          '';
        };
      };
    };
}
