{
  flake.modules.nixos.nftables =
    { config, lib, ... }:
    let
      cfg = config.networking.nftables.filter;
      formatPorts = ports: lib.concatMapStringsSep ", " toString ports;
      trustedRules = lib.concatMapStringsSep "\n" (iface: ''iifname "${iface}" accept'') cfg.trustedInterfaces;
      tcpRule = lib.optionalString (cfg.allowedTCPPorts != [ ]) ''tcp dport { ${formatPorts cfg.allowedTCPPorts} } accept'';
      udpRule = lib.optionalString (cfg.allowedUDPPorts != [ ]) ''udp dport { ${formatPorts cfg.allowedUDPPorts} } accept'';
    in
    {
      options.networking.nftables.filter = {
        trustedInterfaces = lib.mkOption {
          type = lib.types.listOf lib.types.str;
          default = [ ];
          description = "Interfaces whose ingress traffic is unconditionally accepted.";
        };
        allowedTCPPorts = lib.mkOption {
          type = lib.types.listOf lib.types.port;
          default = [ 22 ];
          description = "TCP ports allowed on ingress.";
        };
        allowedUDPPorts = lib.mkOption {
          type = lib.types.listOf lib.types.port;
          default = [ ];
          description = "UDP ports allowed on ingress.";
        };
        extraForwardRules = lib.mkOption {
          type = lib.types.lines;
          default = "";
          description = "Additional rules appended to the inet filter forward chain.";
        };
        extraInputRules = lib.mkOption {
          type = lib.types.lines;
          default = "";
          description = "Additional rules appended to the inet filter input chain.";
        };
      };

      config.networking.nftables = {
        enable = true;
        tables.filter = {
        family = "inet";
        content = ''
          chain input {
            type filter hook input priority filter; policy drop;

            iif lo accept
            ${trustedRules}
            ct state { established, related } accept
            ct state invalid drop

            ip6 nexthdr icmpv6 icmpv6 type {
              echo-request,
              nd-neighbor-solicit,
              nd-neighbor-advert,
              nd-router-advert,
              mld-listener-query,
            } accept
            ip protocol icmp icmp type echo-request accept

            ${tcpRule}
            ${udpRule}
            ${cfg.extraInputRules}
          }

          chain forward {
            type filter hook forward priority filter; policy drop;

            ${cfg.extraForwardRules}
          }

          chain output {
            type filter hook output priority filter; policy accept;
          }
        '';
        };
      };
    };
}
