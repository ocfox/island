{ self, config, ... }:
let
  nixos = config.flake.modules.nixos;
in
{
  # Minimal core configuration shared across managed hosts (except useCore = false).
  flake.modules.nixos.core =
    { pkgs, ... }:
    {
      imports =
        (with nixos; [
          users
          dotfiles
          nix
          ssh
        ])
        ++ [ self.kix.nixosModule ];

      systemd.tmpfiles.rules = [ "d /var/lib/kix 0700 root root -" ];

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
