{ self, config, ... }:
let
  island = config.island;
in
{
  hosts.gallery = {
    system = "x86_64-linux";
    stateVersion = "25.11";
    module =
      {
        lib,
        pkgs,
        config,
        ...
      }:
      let
        qbittorrentDirect =
          let
            wrapper = pkgs.writeShellScript "qbittorrent-direct" ''
              if [ "$(${pkgs.coreutils}/bin/id -gn)" != "direct-net" ]; then
                printf -v cmd '%q ' "${pkgs.qbittorrent}/bin/qbittorrent" "$@"
                exec /run/wrappers/bin/sg direct-net -c "exec $cmd"
              fi
              exec "${pkgs.qbittorrent}/bin/qbittorrent" "$@"
            '';
          in
          pkgs.symlinkJoin {
            name = "qbittorrent-direct";
            paths = [ pkgs.qbittorrent ];
            postBuild = ''
              rm $out/bin/qbittorrent
              ln -s ${wrapper} $out/bin/qbittorrent
            '';
          };
      in
      {
        imports = (
          with self.modules.nixos; [
            boot
            steam
            networkd
            workstation
            vertere
            concord
            tokend
            lived
            lact
          ]
        ) ++ [ ./_displays.nix ];

        services.tokend = {
          enable = true;
          secretFile = "/home/ib/.config/tokend/secret";
        };
        kix.secrets.lived-secret = {
          materialize = true;
          owner = config.my.name;
          mode = "0400";
        };
        services.lived = {
          enable = true;
          secretFile = config.kix.secrets.lived-secret.path;
          # Bracket IPv6 for Go's net.Listen; stay loopback until gallery's Rayfish IPv6 is set.
          metricsAddr =
            if island.mesh.hosts.gallery != null then
              "[${island.mesh.hosts.gallery}]:8765"
            else
              "127.0.0.1:8765";
        };
        nix.registry.self.flake = self;
        nix.settings.system-features = [ "gccarch-znver5" ];
        boot.initrd.availableKernelModules = [
          "nvme"
          "xhci_pci"
          "xhci_pci_prom21"
          "ahci"
          "usbhid"
          "sd_mod"
        ];
        boot.kernelModules = [
          "kvm-amd"
          "ntsync"
          "nct6775"
        ];
        boot.kernelParams = [
          "mitigations=off"
          "amdgpu.vm_update_mode=3"
          "preempt=lazy"
        ];
        boot.kernel.sysfs.kernel.mm.transparent_hugepage = {
          enabled = "always";
          defrag = "defer+madvise";
          shmem_enabled = "within_size";
        }
        // lib.genAttrs
          [
            "hugepages-64kB"
            "hugepages-128kB"
            "hugepages-256kB"
            "hugepages-512kB"
            "hugepages-1024kB"
            "hugepages-2048kB"
          ]
          (_: {
            enabled = "inherit";
            shmem_enabled = "inherit";
          });
        boot.tmp = {
          useTmpfs = true;
          tmpfsHugeMemoryPages = "within_size";
        };
        zramSwap.algorithm = "zstd";

        hardware.opentabletdriver.enable = true;

        hardware.cpu.amd.updateMicrocode = true;
        hardware.keyboard.qmk.enable = true;
        hardware.amdgpu = {
          initrd.enable = true;
          opencl.enable = true;
          overdrive.enable = true;
        };
        services.udev.packages = with pkgs.local; [
          rx6800xt
          m220
        ];
        programs.gamemode.enable = true;
        programs.nh = {
          enable = true;
          flake = "${config.my.home}/island";
        };

        security.soteria.enable = true;

        services.bootvine.enable = true;
        services.btrfs.autoScrub = {
          enable = true;
          interval = "monthly";
          fileSystems = [ "/" ];
        };

        programs.compsize.enable = true;

        services.concord.enable = true;
        services.vertere.enable = true;
        services.lact.enable = true;
        hardware.i2c.enable = true;
        services.rayfish.enable = true;
        environment.sessionVariables.LIBVA_DRIVER_NAME = "radeonsi";
        programs.nix-ld.enable = true;
        programs.fuse.enable = true;
        environment.systemPackages = [ pkgs.pkgsRocm.blender ];
        my.packages = with pkgs; [
          qbittorrentDirect
          vesktop
          rclone
          local.zen-browser
          local.spotify
          local.lichii
          local.rx6800xt
        ];
        hardware.bluetooth.enable = true;
        services.blueman.enable = true;
        networking.firewall.enable = false;
        boot.binfmt.emulatedSystems = [ "aarch64-linux" ];
        fileSystems."/" = {
          device = "/dev/disk/by-uuid/fe0ecfb9-db21-43f0-915a-70c37765f181";
          fsType = "btrfs";
          options = [
            "compress=zstd"
            "noatime"
          ];
        };
        fileSystems."/boot" = {
          device = "/dev/disk/by-uuid/3307-5F4E";
          fsType = "vfat";
        };
      };
  };
}
