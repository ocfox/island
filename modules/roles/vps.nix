{ config, ... }:
let
  nixos = config.flake.modules.nixos;
  cloudModules = config.island.cloudKernelModules.all;
in
{
  # Cloud VPS role (purely additive over core, zero mkForce overrides).
  flake.modules.nixos.vps =
    {
      config,
      lib,
      pkgs,
      modulesPath,
      ...
    }:
    {
      imports = [
        (modulesPath + "/profiles/qemu-guest.nix")
        (modulesPath + "/profiles/perlless.nix")
        nixos.boot
        nixos.nftables
      ];

      boot = {
        growPartition = lib.mkDefault true;
        loader = {
          grub.enable = lib.mkDefault false;
          efi.canTouchEfiVariables = false;
          limine = {
            efiSupport = lib.mkDefault true;
            efiInstallAsRemovable = lib.mkDefault true;
            maxGenerations = 5;
          };
        };
        initrd = {
          availableKernelModules = cloudModules;
          kernelModules = [ ];
        };
        kernelModules = [ ];
        extraModulePackages = [ ];
        kernelParams = [
          "console=tty1"
          "console=ttyS0,115200"
          "console=ttyAMA0,115200"
        ];
        supportedFilesystems = lib.mkDefault [
          "btrfs"
          "ext4"
          "vfat"
        ];
      };

      hardware.enableRedistributableFirmware = lib.mkDefault false;
      i18n.extraLocales = lib.mkDefault [ ];

      documentation = {
        enable = lib.mkDefault false;
        man.enable = lib.mkDefault false;
        nixos.enable = lib.mkDefault false;
        info.enable = lib.mkDefault false;
        doc.enable = lib.mkDefault false;
      };

      fonts.fontconfig.enable = lib.mkDefault false;

      programs = {
        command-not-found.enable = lib.mkDefault false;
        nano.enable = lib.mkDefault false;
        bash.completion.enable = lib.mkDefault false;
        git.package = lib.mkDefault pkgs.gitMinimal;
      };

      nix = {
        registry = lib.mkDefault { };
        settings.nix-path = lib.mkDefault [ ];
        channel.enable = lib.mkDefault false;
      };
      system.tools.nixos-rebuild.enable = lib.mkDefault false;

      zramSwap = {
        enable = lib.mkDefault true;
        algorithm = lib.mkDefault "zstd";
        memoryPercent = lib.mkDefault 50;
      };

      services.btrfs.autoScrub = {
        enable = lib.mkDefault (lib.any (fs: fs.fsType == "btrfs") (lib.attrValues config.fileSystems));
        interval = lib.mkDefault "monthly";
      };

      networking = {
        dhcpcd.enable = false;
        firewall.enable = false;
        useNetworkd = true;
        usePredictableInterfaceNames = false;
        nameservers = lib.mkDefault [
          "1.1.1.1"
          "8.8.8.8"
          "2606:4700:4700::1111"
          "2001:4860:4860::8888"
        ];
        nftables.enable = true;
      };

      systemd.network = {
        enable = true;
        networks."10-eth0" = {
          matchConfig.Name = "eth0";
          networkConfig.DHCP = lib.mkDefault "yes";
          linkConfig.RequiredForOnline = lib.mkDefault "routable";
        };
      };
    };
}
