{ inputs, config, ... }:
let
  nixos = config.flake.modules.nixos;
in
{
  # Graphical desktop workstation role (purely additive over core).
  flake.modules.nixos.workstation =
    { config, pkgs, ... }:
    {
      imports = with nixos; [
        shell
        tailscale
        i18n
        helix
        xdg
        fonts
        fcitx
        audio
        fetch
        foot
        mako
        gtk
        mpv
        sway
        waybar
      ];

      nix = {
        registry.nixpkgs.flake = inputs.nixpkgs;
        settings.nix-path = [ "nixpkgs=${inputs.nixpkgs}" ];
      };

      hardware.enableRedistributableFirmware = true;
      services.pcscd.enable = true;
      services.gvfs.enable = true;
      networking.wireless.iwd.enable = true;
      services.scx-loader = {
        enable = true;
        config.default_sched = "scx_lavd";
      };

      users.users.${config.my.name}.extraGroups = [
        "adbusers"
        "podman"
        "seat"
        "realtime"
        "dialout"
        "libvirtd"
      ];

      environment.systemPackages = [ pkgs.age-plugin-yubikey ];

      programs.fish.shellAliases = {
        agy = "swaymsg exec 'nix run github:jacopone/antigravity-nix#google-antigravity-no-fhs --override-input nixpkgs nixpkgs'";
        usd = "uwsm start default";
      };

      my.packages = with pkgs; [
        gh
        nautilus
        dino
      ];
    };
}
