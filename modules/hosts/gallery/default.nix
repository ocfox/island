{ self, ... }:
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
            lact
          ]
        ) ++ [ ./_displays.nix ];

        services.deploy-target.detach = true;
        services.tokend = {
          enable = true;
          secretFile = "/home/ib/.config/tokend/secret";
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

        documentation = {
          nixos.enable = false;
          info.enable = false;
        };
        environment.defaultPackages = [ ];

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
        # Upstream/NixOS module sets Wants=graphical-session.target without PartOf=/Requisite=,
        # so Restart=on-failure resurrects graphical-session.target 1s after compositor exit.
        systemd.user.services.polkit-soteria = {
          wants = lib.mkForce [ ];
          requisite = [ "graphical-session.target" ];
          partOf = [ "graphical-session.target" ];
        };

        services.kmscon.config.font-name = "BlexMono Nerd Font Mono";
        services.bootvine = {
          enable = true;
          kmscon.enable = true;
        };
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

        # Keep global THP=always for heavy desktop workloads while avoiding 2 MiB
        # hugepage waste on small persistent background daemons (systemd v260+).
        systemd.services = lib.genAttrs [
          "bpftune"
          "concord"
          "dbus-broker"
          "deployd"
          "lactd"
          "ntpd-rs"
          "polkit"
          "rayfish"
          "scx_loader"
        ] (_: { serviceConfig.MemoryTHP = "disable"; });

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
