{ lib, pkgs, ... }:
let
  bg = pkgs.fetchurl {
    url = "https://s3.s4r.in/ai/golden-fish";
    name = "golden-fish";
    hash = "sha256-MUjitS6MOtmwncu0WVhpM2LMH8/5Bvap8AE6JPnYPbE=";
  };
  icc = pkgs.fetchurl {
    url = "https://s3.s4r.in/279c9.icc";
    name = "279c9.icc";
    hash = "sha256-Igh6nsu4oKqDWTc4/c98DbH645hN5BjyGU9/xIvBbTw=";
  };
  swaymsg = lib.getExe' pkgs.local.sway "swaymsg";
  jq = lib.getExe pkgs.jq;
  hdrToggle = pkgs.writeShellScript "sway-hdr-toggle" ''
    if ${swaymsg} -t get_outputs -r | ${jq} -e '.[] | select(.name == "DP-1") | .hdr' >/dev/null 2>&1; then
      ${swaymsg} output DP-1 hdr off color_profile icc ${icc}
    else
      ${swaymsg} output DP-1 color_profile gamma22 hdr on
    fi
  '';
in
{
  my.sway = {
    lockWallpaper = bg;
    extraConfig = ''
      bindsym Mod4+Shift+equal exec ${hdrToggle}

      output "HDMI-A-1" {
        bg ${bg} fill
        mode 3840x2160
        scale 3
      }

      output "DP-1" {
        bg ${bg} fill
        mode 3840x2160
        position 0 0
        scale 2
        render_bit_depth 10
        subpixel rgb
        max_render_time 4
        adaptive_sync on
        color_profile icc ${icc}
        hdr off
      }

      workspace "10" output "HDMI-A-1"
    '';
  };

  my.waybar.brightnessDevice = "card1-DP-1";

  programs.fish.shellAliases.gssm = "gamescope -W 3840 -H 2160 -r 120 -f --adaptive-sync --cursor-scale-height 2160 --mangoapp -e -- steam -gamepadui";
}
