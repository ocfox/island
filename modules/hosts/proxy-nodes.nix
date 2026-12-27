{ self, config, lib, ... }:
let
  mkProxyNode =
    {
      name,
      ipv6,
      relayDomain ? null,
      stateVersion ? "26.11",
      device ? "/dev/nvme0n1",
    }:
    let
      wg = lib.findFirst (e: e.server.host == name) null config.island.wireguard.kumoExits;
      wgReady =
        wg != null
        && wg.server.publicKey != ""
        && wg.client.publicKey != ""
        && builtins.pathExists (self + "/secrets/${wg.server.secretName}.age")
        && builtins.pathExists (self + "/secrets/${wg.client.secretName}.age");
    in
    {
      system = "x86_64-linux";
      inherit stateVersion;
      module =
        { config, ... }:
        {
          imports = with self.modules.nixos; [
            vps
            rayfish
            iroh-relay
            shell
            disko
            concord-server
          ];

          services.rayfish.enable = true;
          services.deploy-target.healthCheck = ''
            systemctl is-active --quiet concord-server
          '';

          services.iroh-relay = lib.mkIf (relayDomain != null) {
            enable = true;
            acmeDomain = relayDomain;
            openFirewall = true;
          };

          services.concord-server = {
            enable = true;
            secretName = "${name}-concord";
          };

          disko.layout.device = device;

          systemd.network.networks."10-eth0" = {
            address = [ ipv6 ];
          };

          boot.kernel.sysctl = lib.mkIf wgReady {
            "net.ipv4.conf.all.forwarding" = 1;
            "net.ipv6.conf.all.forwarding" = 1;
          };

          kix.secrets = lib.mkIf wgReady {
            ${wg.server.secretName}.materialize = true;
          };

          networking.wireguard.interfaces = lib.mkIf wgReady {
            ${wg.iface} = {
              ips = [ "${wg.server.ip}/24" ];
              listenPort = wg.port;
              privateKeyFile = config.kix.secrets.${wg.server.secretName}.path;
              peers = [
                {
                  publicKey = wg.client.publicKey;
                  allowedIPs = [ "${wg.client.ip}/32" ];
                }
              ];
            };
          };

          networking.nftables.filter = {
            trustedInterfaces = lib.optional wgReady wg.iface;
            allowedTCPPorts = [ 22 ];
            allowedUDPPorts = [ 443 ] ++ lib.optional wgReady wg.port;
            extraForwardRules = lib.mkIf wgReady ''
              iifname "${wg.iface}" oifname "eth0" accept
              iifname "eth0" oifname "${wg.iface}" ct state { established, related } accept
            '';
          };

          networking.nftables.tables.nat = lib.mkIf wgReady {
            family = "ip";
            content = ''
              chain postrouting {
                type nat hook postrouting priority srcnat; policy accept;

                iifname "${wg.iface}" oifname "eth0" masquerade
              }
            '';
          };
        };
    };
in
{
  hosts = {
    kiri = mkProxyNode {
      name = "kiri";
      ipv6 = "2406:da14:1df9:1600:6093:cdb3:6cc5:86b1/128";
    };
    moss = mkProxyNode {
      name = "moss";
      ipv6 = "2406:da12:76e:3b00:fb99:f08c:1671:c046/128";
      relayDomain = "iroh-moss.${config.island.domains.primary}";
    };
    reef = mkProxyNode {
      name = "reef";
      ipv6 = "2406:da18:1a85:4400:bf4:5ee4:68c8:479d/128";
      relayDomain = "iroh-reef.${config.island.domains.primary}";
    };
  };
}
