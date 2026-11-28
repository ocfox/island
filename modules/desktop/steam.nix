{
  flake.modules.nixos.steam =
    { pkgs, config, ... }:
    {
      programs.steam = {
        enable = true;
        package = pkgs.steam.override {
          extraProfile = ''
            export XCURSOR_PATH="${pkgs.apple-cursor}/share/icons''${XCURSOR_PATH:+:$XCURSOR_PATH}"
            export XCURSOR_THEME="macOS"
            export XCURSOR_SIZE=24
          '';
        };
      };
      programs.gamescope = {
        enable = true;
        capSysNice = false;
      };
      hardware.xpadneo.enable = true;
      # Prevent blanket hidraw rules (e.g. 50-qmk.rules) from exposing xpadneo's
      # raw hidraw node to user apps, which causes Steam/SDL to grab it with
      # SDL_JOYSTICK_HIDAPI_XBOX_360 instead of xpadneo's evdev device.
      services.udev.packages = [
        (pkgs.writeTextFile {
          name = "xpadneo-hidraw-udev";
          destination = "/etc/udev/rules.d/65-xpadneo-hidraw.rules";
          text = ''
            SUBSYSTEM=="hidraw", SUBSYSTEMS=="hid", DRIVERS=="xpadneo", TAG-="uaccess", TAG-="udev-acl", GROUP="root", MODE="0600"
          '';
        })
      ];
      services.seatd.enable = true;
      environment.systemPackages = with pkgs; [
        gamescope-wsi
        mangohud
      ];
      systemd.tmpfiles.rules = [
        "r /home/${config.my.name}/.local/share/Steam/public/steam_tray_mono.png"
      ];
    };
}
