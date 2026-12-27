{ config, ... }:
let
  nixos = config.flake.modules.nixos;
in
{
  # Minimal core configuration shared across managed hosts (except useCore = false).
  flake.modules.nixos.core =
    { lib, pkgs, ... }:
    {
      imports = with nixos; [
        users
        dotfiles
        nix
        ssh
        deploy-target
      ];

      services.deploy-target.enable = lib.mkDefault true;

      security.sudo.enable = false;
      security.sudo-rs.enable = false;
      security.run0 = {
        enable = true;
        sudo-shim.enable = true;
        wheelNeedsPassword = false;
      };

      environment.systemPackages = with pkgs; [
        curl
        bind
        htop
        ripgrep
      ];
    };
}
