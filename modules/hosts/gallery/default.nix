{ self, ... }:
{
  hosts.gallery = {
    system = "x86_64-linux";
    stateVersion = "25.11";
    hostKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIIXy3v9Nss7GHEzbsRBgmU+lUGPyl8mwZySBzYR1cVG+ root@everstone";
    module =
      {
        lib,
        pkgs,
        config,
        ...
      }:
      {
        imports = with self.modules.nixos; [
          boot
          steam
          networkd
          desktop
          waybar
          aqua
          vertere
          sing-box
          zen
          blender
          tokend
          lived
        ];
        services.tokend = {
          enable = true;
          secretFile = "/home/ib/.config/tokend/secret";
        };
        services.lived = {
          enable = true;
          secretFile = "/home/ib/.config/lived/secret";
        };
        nix.registry.self.flake = self;
        boot.loader.limine.extraEntries = ''
          /Windows
              comment: Windows Boot Manager (nvme0n1p4)
              protocol: efi_chainload
              path: boot():/EFI/Microsoft/Boot/bootmgfw.efi
        '';
        boot.initrd.availableKernelModules = [
          "nvme"
          "xhci_pci"
          "ahci"
          "usbhid"
          "sd_mod"
        ];
        boot.kernelModules = [
          "kvm-amd"
          "ntsync"
        ];

        hardware.opentabletdriver.enable = true;

        hardware.cpu.amd.updateMicrocode = true;
        hardware.keyboard.qmk.enable = true;
        hardware.amdgpu = {
          initrd.enable = true;
          opencl.enable = true;
        };
        services.udev.packages = [ pkgs.local.rx6800xt ];
        programs.gamemode.enable = true;
        programs.nh = {
          enable = true;
          flake = "/home/${config.my.name}/island";
        };

        security.sudo.enable = false;
        security.sudo-rs.enable = false;
        security.run0 = {
          enable = true;
          sudo-shim.enable = true;
          wheelNeedsPassword = false;
        };
        security.soteria.enable = true;

        services.bootvine.enable = true;
        services.btrfs.autoScrub = {
          enable = true;
          interval = "monthly";
          fileSystems = [ "/" ];
        };

        services.earlyoom.enable = lib.mkForce false;

        environment.etc."machine-id".text =
          builtins.hashString "md5" config.networking.hostName + "\n";

        kix.secrets.test = { };
        services.sing-box.enable = true;
        services.vertere.enable = true;
        hardware.i2c.enable = true;
        services.aqua = {
          enable = true;
          # tailscale only: the API is unauthenticated and the host firewall is off
          serveAddr = "100.64.0.1";
        };
        environment.sessionVariables.LIBVA_DRIVER_NAME = "radeonsi";
        programs.nix-ld.enable = true;
        programs.fuse.enable = true;
        my.packages = with pkgs; [
          qbittorrent
          vesktop
          spotify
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
