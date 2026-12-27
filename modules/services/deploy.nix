{ config, ... }:
let
  island = config.island;
in
{
  # Modern zero-polling push deployer over the Rayfish P2P mesh:
  # - deploy-agent: tiny stdlib HTTP listener bound strictly to each node's rayfish0 IPv6
  #   address, HMAC-authenticated with kix secret `deploy-token`, zero local Nix eval
  #   (max-jobs = 0) with rollback watchdog + health checks.
  # - deploy-coordinator (kumo): HTTPS webhook behind Caddy (deploy.s4r.in/hook) that
  #   dispatches canary waves over Rayfish (kiri -> fleet -> gallery -> kumo).
  flake.modules.nixos.deploy-agent =
    {
      config,
      options,
      lib,
      pkgs,
      ...
    }:
    let
      cfg = config.services.deploy-agent;
      host = config.networking.hostName;
      meshIp = island.mesh.hosts.${host} or null;
      kumoIp = island.mesh.hosts.kumo or null;
      switchScript = pkgs.writeShellScript "island-deploy-apply" ''
        set -uo pipefail

        rev="$1"
        target="$2"
        host="${host}"
        short_rev="''${rev:0:7}"
        state_dir=/var/lib/island-deploy
        mkdir -p "$state_dir"

        # Serialize concurrent runs (especially detached self-deploys on kumo).
        exec 9>/run/island-deploy.lock
        if ! flock -n 9; then
          echo "deploy-agent: another deploy is already running" >&2
          exit 1
        fi

        case "$target" in
          /nix/store/*-nixos-system-"$host"-*) ;;
          *)
            echo "deploy-agent: invalid store path for $host: $target" >&2
            exit 1
            ;;
        esac

        current="$(readlink -f /nix/var/nix/profiles/system)"
        if [ "$target" = "$current" ]; then
          printf '%s\n' "$rev" > "$state_dir/last-rev"
          echo "already at $target ($short_rev)"
          exit 0
        fi

        echo "deploy-agent: realising $target ($short_rev) with max-jobs=0"
        if ! nix-store --realise "$target" --option max-jobs 0; then
          echo "deploy-agent: failed to realise $target" >&2
          exit 1
        fi

        if [ ! -x "$current/bin/switch-to-configuration" ]; then
          echo "deploy-agent: current system lacks switch-to-configuration: $current" >&2
          exit 1
        fi

        systemctl stop island-deploy-rollback.timer 2>/dev/null || true
        systemctl reset-failed island-deploy-rollback.service island-deploy-rollback.timer 2>/dev/null || true
        if ! systemd-run --unit=island-deploy-rollback --on-active="${cfg.rollbackDelay}" \
          "$current/bin/switch-to-configuration" test; then
          echo "deploy-agent: failed to arm rollback timer" >&2
          exit 1
        fi

        rollback() {
          local reason="$1"
          "$current/bin/switch-to-configuration" test || true
          systemctl stop island-deploy-rollback.timer 2>/dev/null || true
          systemctl reset-failed island-deploy-rollback.service island-deploy-rollback.timer 2>/dev/null || true
          echo "deploy-agent: rolled back ($reason)" >&2
          exit 1
        }

        if ! "$target/bin/switch-to-configuration" test; then
          rollback "switch-to-configuration test failed"
        fi

        ${lib.optionalString (cfg.healthCheck != "") ''
          hc_ok=0
          for attempt in $(seq 1 10); do
            if (
              set -euo pipefail
              ${cfg.healthCheck}
            ); then
              hc_ok=1
              break
            fi
            sleep 3
          done
          if [ "$hc_ok" -ne 1 ]; then
            rollback "health check failed"
          fi
        ''}

        systemctl stop island-deploy-rollback.timer 2>/dev/null || true
        systemctl reset-failed island-deploy-rollback.service island-deploy-rollback.timer 2>/dev/null || true

        if ! nix-env -p /nix/var/nix/profiles/system --set "$target"; then
          rollback "failed to update system profile"
        fi

        if ! "$target/bin/switch-to-configuration" boot; then
          nix-env -p /nix/var/nix/profiles/system --set "$current" || true
          rollback "switch-to-configuration boot failed"
        fi

        printf '%s\n' "$rev" > "$state_dir/last-rev"
        printf '%s\n' "$target" > "$state_dir/last-applied"
        echo "switched to $target ($short_rev)"
      '';

      agentScript = pkgs.writeScript "island-deploy-agent" ''
        #!${pkgs.python3}/bin/python3
        import hashlib, hmac, json, os, re, socket, subprocess, threading, time
        from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

        HOST = "${host}"
        TARGET_RE = re.compile(rf"^/nix/store/[0-9a-z]{{32}}-nixos-system-{re.escape(HOST)}-[A-Za-z0-9._+-]+$")
        BIND_IP = "${meshIp}"
        PORT = ${toString cfg.port}
        SWITCH_BIN = "${switchScript}"
        DETACH_SELF = ${if cfg.detach then "True" else "False"}
        STATE_DIR = "/var/lib/island-deploy"
        CRED_DIR = os.environ["CREDENTIALS_DIRECTORY"]
        SECRET = open(os.path.join(CRED_DIR, "deploy-token"), "rb").read().strip()

        lock = threading.Lock()
        state = {"lastStatus": "idle", "lastRev": "", "lastTarget": "", "lastAt": 0, "lastOutput": ""}

        def verify(body, sig_header):
            if not sig_header or not sig_header.startswith("sha256="):
                return False
            expected = hmac.new(SECRET, body, hashlib.sha256).hexdigest()
            return hmac.compare_digest(expected, sig_header[7:].strip())

        class V6Server(ThreadingHTTPServer):
            address_family = socket.AF_INET6
            allow_reuse_address = True
            def server_bind(self):
                # Allow binding the rayfish0 address before the interface finishes coming up.
                self.socket.setsockopt(socket.IPPROTO_IPV6, 78, 1)  # IPV6_FREEBIND
                super().server_bind()

        class Handler(BaseHTTPRequestHandler):
            def log_message(self, fmt, *args):
                print(f"deploy-agent: {fmt % args}", flush=True)

            def send_json(self, code, payload):
                data = json.dumps(payload).encode()
                self.send_response(code)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(data)))
                self.end_headers()
                self.wfile.write(data)

            def do_GET(self):
                if self.path != "/status":
                    self.send_json(404, {"error": "not found"})
                    return
                current = os.path.realpath("/nix/var/nix/profiles/system")
                last_rev = ""
                try:
                    last_rev = open(f"{STATE_DIR}/last-rev").read().strip()
                except OSError:
                    pass
                self.send_json(200, {
                    "host": HOST,
                    "current": current,
                    "lastRev": last_rev,
                    **state,
                })

            def do_POST(self):
                if self.path != "/deploy":
                    self.send_json(404, {"error": "not found"})
                    return
                length = int(self.headers.get("Content-Length", "0"))
                body = self.rfile.read(min(length, 65536))
                if not verify(body, self.headers.get("X-Island-Signature", "")):
                    self.send_json(403, {"ok": False, "error": "invalid signature"})
                    return
                try:
                    req = json.loads(body)
                    rev = str(req["rev"])
                    target = str(req["target"])
                except Exception as e:
                    self.send_json(400, {"ok": False, "error": f"bad payload: {e}"})
                    return

                if not TARGET_RE.fullmatch(target):
                    self.send_json(400, {"ok": False, "error": "invalid target for host"})
                    return

                if DETACH_SELF:
                    unit = f"island-deploy-run-{int(time.time())}"
                    subprocess.Popen(
                        ["systemd-run", "--unit", unit, "--collect", SWITCH_BIN, rev, target],
                        stdout=subprocess.DEVNULL,
                        stderr=subprocess.DEVNULL,
                    )
                    state.update({"lastStatus": "scheduled", "lastRev": rev, "lastTarget": target, "lastAt": int(time.time())})
                    self.send_json(202, {"ok": True, "host": HOST, "status": "scheduled", "unit": unit})
                    return

                if not lock.acquire(blocking=False):
                    self.send_json(409, {"ok": False, "error": "deploy already in progress"})
                    return
                try:
                    state.update({"lastStatus": "running", "lastRev": rev, "lastTarget": target, "lastAt": int(time.time())})
                    proc = subprocess.run([SWITCH_BIN, rev, target], capture_output=True, text=True, timeout=300)
                    out = (proc.stdout + proc.stderr)[-2000:]
                    ok = proc.returncode == 0
                    state.update({"lastStatus": "ok" if ok else "failed", "lastOutput": out})
                    self.send_json(200 if ok else 500, {"ok": ok, "host": HOST, "rev": rev, "output": out})
                except Exception as e:
                    state.update({"lastStatus": "failed", "lastOutput": str(e)})
                    self.send_json(500, {"ok": False, "host": HOST, "error": str(e)})
                finally:
                    lock.release()

        os.makedirs(STATE_DIR, exist_ok=True)
        srv = V6Server((BIND_IP, PORT), Handler)
        print(f"deploy-agent: listening on [{BIND_IP}]:{PORT}", flush=True)
        srv.serve_forever()
      '';
    in
    {
      options.services.deploy-agent = {
        enable = lib.mkEnableOption "zero-polling HMAC-authenticated deploy agent on Rayfish IPv6";
        port = lib.mkOption {
          type = lib.types.port;
          default = 9443;
          description = "Mesh-only HTTP listen port.";
        };
        rollbackDelay = lib.mkOption {
          type = lib.types.str;
          default = "120s";
          description = "Rollback watchdog delay before reverting an unconfirmed test activation.";
        };
        detach = lib.mkOption {
          type = lib.types.bool;
          default = false;
          description = "Run switch detached via systemd-run (used on coordinator host kumo).";
        };
        healthCheck = lib.mkOption {
          type = lib.types.lines;
          default = "";
          description = "Shell commands run after `test` activation; non-zero triggers rollback.";
        };
      };

      config = lib.mkIf (cfg.enable && meshIp != null) (
        lib.mkMerge [
          {
            systemd.services.island-deploy-agent = {
              description = "Zero-polling NixOS deploy trigger agent (Rayfish mesh only)";
              after = [ "rayfish.service" ];
              wants = [ "rayfish.service" ];
              wantedBy = [ "multi-user.target" ];
              restartIfChanged = false;
              stopIfChanged = false;
              kixCredentials."deploy-token" = "deploy-token";
              path = [
                config.nix.package
                config.systemd.package
                pkgs.coreutils
                pkgs.iproute2
                pkgs.iputils
                pkgs.util-linux
              ];
              serviceConfig = {
                Type = "simple";
                StateDirectory = "island-deploy";
                ExecStart = agentScript;
                Restart = "always";
                RestartSec = "3s";
              };
            };
          }
          (lib.optionalAttrs (options.networking.nftables ? filter && kumoIp != null) {
            networking.nftables.filter.extraInputRules = ''
              iifname "ray*" ip6 saddr ${kumoIp} tcp dport ${toString cfg.port} accept
            '';
          })
        ]
      );
    };

  flake.modules.nixos.deploy-coordinator =
    {
      config,
      options,
      lib,
      pkgs,
      ...
    }:
    let
      cfg = config.services.deploy-coordinator;
      hostsJson = builtins.toJSON island.mesh.hosts;
      wavesJson = builtins.toJSON cfg.waves;
      coordScript = pkgs.writeScript "island-deploy-coordinator" ''
        #!${pkgs.python3}/bin/python3
        import concurrent.futures, hashlib, hmac, json, os, threading, time, urllib.request, urllib.error
        from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

        LISTEN = ("127.0.0.1", ${toString cfg.port})
        AGENT_PORT = ${toString cfg.agentPort}
        HOSTS = json.loads('${hostsJson}')
        WAVES = json.loads('${wavesJson}')
        BEST_EFFORT = set(json.loads('${builtins.toJSON cfg.bestEffortHosts}'))
        NTFY_URL = "http://127.0.0.1:${toString config.services.ntfy.port}/ci"
        CRED_DIR = os.environ["CREDENTIALS_DIRECTORY"]
        SECRET = open(os.path.join(CRED_DIR, "deploy-token"), "rb").read().strip()

        lock = threading.Lock()
        last_run = {"status": "idle", "rev": "", "results": {}, "at": 0}

        def sign(data):
            return "sha256=" + hmac.new(SECRET, data, hashlib.sha256).hexdigest()

        def verify(data, sig):
            if not sig or not sig.startswith("sha256="):
                return False
            return hmac.compare_digest(sign(data), sig.strip())

        def notify(title, tags, priority, body):
            try:
                req = urllib.request.Request(
                    NTFY_URL,
                    data=body.encode(),
                    headers={"Title": title, "Tags": tags, "Priority": priority},
                    method="POST",
                )
                urllib.request.urlopen(req, timeout=10).read()
            except Exception as e:
                print(f"coordinator: ntfy failed: {e}", flush=True)

        def push_host(host, rev, target):
            ip = HOSTS.get(host)
            if not ip:
                return host, {"ok": False, "error": "no mesh ip"}
            payload = json.dumps({"rev": rev, "target": target}).encode()
            url = f"http://[{ip}]:{AGENT_PORT}/deploy"
            req = urllib.request.Request(
                url,
                data=payload,
                headers={"Content-Type": "application/json", "X-Island-Signature": sign(payload)},
                method="POST",
            )
            try:
                with urllib.request.urlopen(req, timeout=310) as resp:
                    return host, json.loads(resp.read().decode())
            except urllib.error.HTTPError as e:
                return host, {"ok": False, "status": e.code, "error": e.read().decode()[:500]}
            except Exception as e:
                return host, {"ok": False, "error": str(e)}

        def rollout(manifest):
            rev = manifest["rev"]
            short = rev[:7]
            host_map = manifest["hosts"]
            results = {}
            failed = []
            try:
                for idx, wave in enumerate(WAVES, start=1):
                    targets = [h for h in wave if h in host_map]
                    if not targets:
                        continue
                    print(f"coordinator: [{short}] wave {idx}: {targets}", flush=True)
                    with concurrent.futures.ThreadPoolExecutor(max_workers=len(targets)) as pool:
                        futs = {pool.submit(push_host, h, rev, host_map[h]): h for h in targets}
                        for fut in concurrent.futures.as_completed(futs):
                            h, res = fut.result()
                            results[h] = res
                            ok = bool(res.get("ok"))
                            if not ok and h not in BEST_EFFORT:
                                failed.append(h)
                            print(f"coordinator: [{short}] {h} -> ok={ok}", flush=True)
                    if failed:
                        last_run.update({"status": "aborted", "rev": rev, "results": results, "at": int(time.time())})
                        notify(
                            f"deploy: wave {idx} aborted ({short})",
                            "x",
                            "high",
                            f"Failed hosts: {', '.join(failed)}; remaining waves cancelled.",
                        )
                        return
                last_run.update({"status": "ok", "rev": rev, "results": results, "at": int(time.time())})
                summary = ", ".join(
                    f"{h}={r.get('status') if r.get('status') == 'scheduled' else ('ok' if r.get('ok') else 'skip')}"
                    for h, r in sorted(results.items())
                )
                notify(f"deploy: fleet switched ({short})", "white_check_mark", "default", summary)
            finally:
                lock.release()

        class Handler(BaseHTTPRequestHandler):
            def log_message(self, fmt, *args):
                print(f"coordinator: {fmt % args}", flush=True)

            def send_json(self, code, payload):
                data = json.dumps(payload).encode()
                self.send_response(code)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(data)))
                self.end_headers()
                self.wfile.write(data)

            def do_GET(self):
                if self.path == "/health":
                    self.send_json(200, {"ok": True, **last_run})
                    return
                self.send_json(404, {"error": "not found"})

            def do_POST(self):
                if self.path != "/hook":
                    self.send_json(404, {"error": "not found"})
                    return
                length = int(self.headers.get("Content-Length", "0"))
                body = self.rfile.read(min(length, 262144))
                if not verify(body, self.headers.get("X-Island-Signature", "")):
                    self.send_json(403, {"ok": False, "error": "invalid signature"})
                    return
                try:
                    manifest = json.loads(body)
                    assert isinstance(manifest["rev"], str) and isinstance(manifest["hosts"], dict)
                except Exception as e:
                    self.send_json(400, {"ok": False, "error": f"bad manifest: {e}"})
                    return
                if not lock.acquire(blocking=False):
                    self.send_json(409, {"ok": False, "error": "rollout already running"})
                    return
                last_run.update({"status": "running", "rev": manifest["rev"], "results": {}, "at": int(time.time())})
                threading.Thread(target=rollout, args=(manifest,), daemon=True).start()
                self.send_json(202, {"ok": True, "rev": manifest["rev"], "status": "accepted"})

        srv = ThreadingHTTPServer(LISTEN, Handler)
        print(f"coordinator: listening on {LISTEN[0]}:{LISTEN[1]}", flush=True)
        srv.serve_forever()
      '';
    in
    {
      options.services.deploy-coordinator = {
        enable = lib.mkEnableOption "HMAC-verified push deploy coordinator behind Caddy";
        domain = lib.mkOption {
          type = lib.types.str;
          default = "deploy.${island.domains.primary}";
          description = "Public domain (proxied via Cloudflare for IPv4 GitHub Actions runners).";
        };
        port = lib.mkOption {
          type = lib.types.port;
          default = 9444;
          description = "Loopback HTTP listen port behind Caddy.";
        };
        agentPort = lib.mkOption {
          type = lib.types.port;
          default = 9443;
          description = "Remote deploy-agent port on Rayfish mesh.";
        };
        waves = lib.mkOption {
          type = lib.types.listOf (lib.types.listOf lib.types.str);
          default = [
            [ "kiri" ]
            [ "moss" "reef" "wren" "mill" "chest" ]
            [ "gallery" ]
            [ "kumo" ]
          ];
          description = "Ordered canary rollout waves.";
        };
        bestEffortHosts = lib.mkOption {
          type = lib.types.listOf lib.types.str;
          default = [ "gallery" ];
          description = "Hosts whose failure/offline state does not abort subsequent waves.";
        };
      };

      config = lib.mkIf cfg.enable {
        systemd.services.island-deploy-coordinator = {
          description = "Canary wave push deploy coordinator over Rayfish mesh";
          after = [ "rayfish.service" "network-online.target" ];
          wants = [ "rayfish.service" "network-online.target" ];
          wantedBy = [ "multi-user.target" ];
          restartIfChanged = false;
          stopIfChanged = false;
          kixCredentials."deploy-token" = "deploy-token";
          serviceConfig = {
            Type = "simple";
            DynamicUser = true;
            ExecStart = coordScript;
            Restart = "always";
            RestartSec = "3s";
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
