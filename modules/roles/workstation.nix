{ inputs, config, ... }:
let
  nixos = config.flake.modules.nixos;
in
{
  # Graphical desktop workstation role (purely additive over core).
  flake.modules.nixos.workstation =
    { config, lib, pkgs, ... }:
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
      environment.sessionVariables.WLR_RENDERER = "vulkan";

      programs.gpu-screen-recorder.enable = true;
      programs.fish.shellAliases = {
        agy = "swaymsg exec 'nix run github:jacopone/antigravity-nix#google-antigravity-no-fhs --override-input nixpkgs nixpkgs'";
        usd = "uwsm start default";
      };

      my.sway.extraConfig = ''
        bindsym Mod4+t exec ${lib.getExe pkgs.local.vertere} shot
        bindsym Mod4+y exec ${lib.getExe pkgs.local.vertere} select
        bindsym Mod4+Shift+p exec ${lib.getExe pkgs.local.grimshot} --notify --cursor copy output
        bindsym Mod4+Shift+s exec ${lib.getExe pkgs.local.grimshot} --notify copy area
        bindsym Mod4+Shift+w exec ${lib.getExe pkgs.local.grimshot} --notify copy active

        assign [app_id="google-chrome"] 1
        assign [app_id="org.telegram.desktop"] 3
        for_window [app_id="org.telegram.desktop" title="^TelegramDesktop$"] floating enable
        for_window [title="Feishu Meetings"] floating enable

        exec uwsm app -- google-chrome-stable
        exec uwsm app -- Telegram
      '';

      my.packages = with pkgs; [
        gh
        nautilus
        dino
        swayimg
        local.vertere
        local.grimshot
        (google-chrome.override {
          commandLineArgs = [
            "--wayland-text-input-version=3"
            "--enable-zero-copy"
            "--enable-features=WaylandWindowDecorations,AcceleratedVideoDecodeLinuxGL,AcceleratedVideoDecodeLinuxZeroCopyGL,VaapiIgnoreDriverChecks,EnableTabMuting"
          ];
        })
        telegram-desktop
      ];
    };
}
