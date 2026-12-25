{ inputs, ... }:
{
  flake.modules.nixos.disko =
    { config, lib, ... }:
    let
      cfg = config.disko.layout;
      btrfsOpts = [
        "compress=zstd"
        "noatime"
        "discard=async"
      ];
      rootContent =
        if cfg.fs == "btrfs" then
          {
            type = "btrfs";
            extraArgs = [ "-f" ];
            subvolumes = {
              "/rootfs" = {
                mountpoint = "/";
                mountOptions = btrfsOpts ++ [ "x-systemd.growfs" ];
              };
              "/nix" = {
                mountpoint = "/nix";
                mountOptions = btrfsOpts;
              };
              "/home" = {
                mountpoint = "/home";
                mountOptions = btrfsOpts;
              };
            }
            // lib.optionalAttrs (cfg.swapSize != null) {
              "/swap" = {
                mountpoint = "/.swapvol";
                swap.swapfile.size = cfg.swapSize;
              };
            };
          }
        else
          {
            type = "filesystem";
            format = "ext4";
            mountpoint = "/";
            extraArgs = [
              "-L"
              "nixos"
            ];
          };
    in
    {
      imports = [
        inputs.disko.nixosModules.default
      ];

      options.disko.layout = {
        device = lib.mkOption {
          type = lib.types.nullOr lib.types.str;
          default = null;
          description = "Target disk device for the standard GPT + ESP + root layout.";
        };
        fs = lib.mkOption {
          type = lib.types.enum [
            "btrfs"
            "ext4"
          ];
          default = "btrfs";
          description = "Root filesystem type.";
        };
        espSize = lib.mkOption {
          type = lib.types.str;
          default = "500M";
          description = "Size of the EFI System Partition.";
        };
        swapSize = lib.mkOption {
          type = lib.types.nullOr lib.types.str;
          default = null;
          description = "Optional btrfs swapfile size (e.g. \"2G\").";
        };
        biosBoot = lib.mkOption {
          type = lib.types.bool;
          default = true;
          description = "Auto-configure Limine BIOS bootloader on disko.layout.device.";
        };
      };

      config = {
        disko.devices = lib.mkIf (cfg.device != null) {
          disk.disk1 = {
            type = "disk";
            device = cfg.device;
            content = {
              type = "gpt";
              partitions = {
                MBR = {
                  type = "EF02";
                  size = "1M";
                  priority = 1;
                };
                ESP = {
                  type = "EF00";
                  size = cfg.espSize;
                  content = {
                    type = "filesystem";
                    format = "vfat";
                    mountpoint = "/boot";
                    mountOptions = [ "umask=0077" ];
                  };
                };
                root = {
                  size = "100%";
                  content = rootContent;
                };
              };
            };
          };
        };

        boot.loader.limine = lib.mkIf (cfg.device != null && cfg.biosBoot) {
          biosSupport = lib.mkDefault true;
          biosDevice = lib.mkDefault cfg.device;
          partitionIndex = lib.mkDefault 1;
        };

        # Upstream disko only remaps boot.loader.grub.devices inside the QEMU
        # image builder VM (where the target disk is always /dev/vda).
        disko.imageBuilder.extraConfig = lib.mkIf config.boot.loader.limine.biosSupport {
          boot.loader.limine.biosDevice = lib.mkForce "/dev/vda";
        };
      };
    };
}
