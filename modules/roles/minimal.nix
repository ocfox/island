{ config, ... }:
let
  nixos = config.flake.modules.nixos;
in
{
  # Ultra-minimal headless server profile (paired with useCore = false).
  flake.modules.nixos.minimal =
    {
      lib,
      pkgs,
      modulesPath,
      ...
    }:
    {
      imports = [
        (modulesPath + "/profiles/perlless.nix")
        (modulesPath + "/profiles/minimal.nix")
        (modulesPath + "/profiles/headless.nix")
        nixos.ssh
      ];

      nix = {
        enable = lib.mkDefault true;
        channel.enable = lib.mkDefault false;
      };

      system.tools = {
        nixos-rebuild.enable = lib.mkDefault false;
        nixos-option.enable = lib.mkDefault false;
        nixos-install.enable = lib.mkDefault false;
        nixos-build-vms.enable = lib.mkDefault false;
        nixos-enter.enable = lib.mkDefault false;
        nixos-generate-config.enable = lib.mkDefault false;
      };

      boot.loader = {
        grub.enable = false;
        limine = {
          enable = lib.mkDefault true;
          efiInstallAsRemovable = lib.mkDefault true;
        };
        efi.canTouchEfiVariables = false;
      };

      boot.kernelParams = [ "audit=0" ];
      boot.initrd.includeDefaultModules = false;
      boot.initrd.systemd.tpm2.enable = false;

      i18n = {
        defaultLocale = lib.mkForce "C.UTF-8";
        supportedLocales = [ "C.UTF-8/UTF-8" ];
        glibcLocales = null;
        extraLocales = lib.mkForce [ ];
        extraLocaleSettings = lib.mkForce { };
      };

      systemd.coredump.enable = false;
      boot.initrd.services.lvm.enable = false;
      services.lvm.enable = false;
      boot.growPartition = false;

      security.sudo-rs.enable = true;
      security.sudo.enable = false;

      services.openssh.settings.PermitRootLogin = "prohibit-password";

      environment.systemPackages = [ pkgs.bashInteractive ];
    };
}
