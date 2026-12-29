{
  flake.modules.nixos.boot =
    {
      lib,
      config,
      pkgs,
      ...
    }:
    {
      boot.loader = {
        timeout = lib.mkDefault 3;
        limine = {
          enable = lib.mkDefault true;
          enableNg = lib.mkDefault true;
          maxGenerations = lib.mkDefault 10;
        };
        efi.canTouchEfiVariables = lib.mkDefault true;
      };

      system.nixos-init.enable = lib.mkDefault true;
      system.etc.overlay.enable = lib.mkDefault true;
      system.etc.overlay.mutable = lib.mkDefault false;
      security.protectKernelImage = lib.mkDefault true;

      boot.kernelPackages = lib.mkDefault pkgs.linuxPackages_latest;
      boot.kernelModules = [
        "tcp_bbr"
        "sch_fq"
      ];
      boot.kernel.sysctl = {
        "net.core.default_qdisc" = lib.mkDefault "fq";
        "net.ipv4.tcp_congestion_control" = lib.mkDefault "bbr";
        "vm.swappiness" = lib.mkDefault 150;
        "vm.page-cluster" = lib.mkDefault 0;
        "vm.watermark_boost_factor" = lib.mkDefault 0;
        "vm.watermark_scale_factor" = lib.mkDefault 125;
      };

      zramSwap.enable = lib.mkDefault true;

      services = {
        bpftune.enable = lib.mkDefault true;
        timesyncd.enable = lib.mkDefault false;
        ntpd-rs.enable = lib.mkDefault true;
      };

      systemd.oomd = {
        enable = lib.mkDefault true;
        enableRootSlice = lib.mkDefault true;
        enableSystemSlice = lib.mkDefault true;
        enableUserSlices = lib.mkDefault true;
      };

      environment.etc = {
        "machine-id".text = lib.mkDefault (builtins.hashString "md5" config.networking.hostName + "\n");
        "NIXOS".text = lib.mkDefault "";
      };
    };
}
