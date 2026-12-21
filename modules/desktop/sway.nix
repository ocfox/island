{ ... }:
{
  flake.modules.nixos.sway =
    {
      lib,
      pkgs,
      config,
      ...
    }:
    let
      vertere = pkgs.local.vertere;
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
      syncTheme = pkgs.writeShellScript "sway-sync-theme" ''
        GSETTINGS=${lib.getExe' pkgs.glib "gsettings"}
        $GSETTINGS set org.gnome.desktop.interface cursor-theme macOS
        $GSETTINGS set org.gnome.desktop.interface cursor-size 24
        cur=$($GSETTINGS get org.gnome.desktop.interface color-scheme 2>/dev/null | tr -d "'")
        if [ "$cur" = "prefer-light" ]; then
          $GSETTINGS set org.gnome.desktop.interface icon-theme "Papirus-Light"
        else
          $GSETTINGS set org.gnome.desktop.interface icon-theme "Papirus-Dark"
        fi
      '';
      swayConfig = ''
        font pango:monospace 8.000000
        xwayland force
        floating_modifier Mod4
        default_border pixel 2
        default_floating_border normal 2
        hide_edge_borders smart
        focus_wrapping no
        focus_follows_mouse yes
        focus_on_window_activation smart
        mouse_warping output
        workspace_layout default
        workspace_auto_back_and_forth no
        client.focused #83b6af #83b6af #ffffff #a7c080 #83b6af
        client.focused_inactive #333333 #5f676a #ffffff #484e50 #5f676a
        client.unfocused #2b3339 #2b3339 #888888 #a7c080 #2b3339
        client.urgent #e68183 #e68183 #ffffff #a7c080 #e68183
        client.placeholder #000000 #0c0c0c #ffffff #000000 #0c0c0c
        client.background #ffffff

        bindsym Mod4+0 workspace number 10
        bindsym Mod4+1 workspace number 1
        bindsym Mod4+2 workspace number 2
        bindsym Mod4+3 workspace number 3
        bindsym Mod4+4 workspace number 4
        bindsym Mod4+5 workspace number 5
        bindsym Mod4+6 workspace number 6
        bindsym Mod4+7 workspace number 7
        bindsym Mod4+8 workspace number 8
        bindsym Mod4+9 workspace number 9
        bindsym Mod4+Down focus down
        bindsym Mod4+Left focus left
        bindsym Mod4+Return exec ${lib.getExe' pkgs.foot "footclient"}
        bindsym Mod4+Right focus right
        bindsym Mod4+Shift+0 move container to workspace number 10
        bindsym Mod4+Shift+1 move container to workspace number 1
        bindsym Mod4+Shift+2 move container to workspace number 2
        bindsym Mod4+Shift+3 move container to workspace number 3
        bindsym Mod4+Shift+4 move container to workspace number 4
        bindsym Mod4+Shift+5 move container to workspace number 5
        bindsym Mod4+Shift+6 move container to workspace number 6
        bindsym Mod4+Shift+7 move container to workspace number 7
        bindsym Mod4+Shift+8 move container to workspace number 8
        bindsym Mod4+Shift+9 move container to workspace number 9
        bindsym Mod4+Shift+Down move down
        bindsym Mod4+Shift+Left move left
        bindsym Mod4+Shift+Right move right
        bindsym Mod4+Shift+Up move up
        bindsym Mod4+Shift+a exec ${lib.getExe pkgs.local.macshot}
        bindsym Mod4+Shift+c reload
        bindsym Mod4+Shift+d exec ${lib.getExe' pkgs.wireplumber "wpctl"} set-volume @DEFAULT_AUDIO_SINK@ 5%-
        bindsym Mod4+Shift+e exec ${lib.getExe pkgs.local.powermenu}
        bindsym Mod4+t exec ${lib.getExe vertere} shot
        bindsym Mod4+y exec ${lib.getExe vertere} select
        bindsym Mod4+Shift+h move left
        bindsym Mod4+Shift+j move down
        bindsym Mod4+Shift+k move up
        bindsym Mod4+Shift+l move right
        bindsym Mod4+Shift+m exec ${lib.getExe pkgs.local.monitor-toggle}
        bindsym Mod4+Shift+minus move scratchpad
        bindsym Mod4+Shift+p exec ${lib.getExe pkgs.local.grimshot} --notify --cursor copy output
        bindsym Mod4+Shift+i exec ${lib.getExe' pkgs.procps "pkill"} -USR1 waybar
        bindsym Mod4+Shift+q kill
        bindsym Mod4+Shift+r exec ${lib.getExe pkgs.local.recorder-toggle}
        bindsym Mod4+Shift+s exec ${lib.getExe pkgs.local.grimshot} --notify copy area
        bindsym Mod4+Shift+u exec ${lib.getExe' pkgs.wireplumber "wpctl"} set-volume @DEFAULT_AUDIO_SINK@ 5%+
        bindsym Mod4+Shift+w exec ${lib.getExe pkgs.local.grimshot} --notify copy active
        bindsym Mod4+Up focus up
        bindsym Mod4+a focus parent
        bindsym Mod4+apostrophe exec ${lib.getExe pkgs.swaylock} -i ${bg}
        bindsym Mod4+Shift+equal exec ${hdrToggle}
        bindsym Mod4+b splith
        bindsym Mod4+d move scratchpad
        bindsym Mod4+e layout toggle split
        bindsym Mod4+f fullscreen toggle
        bindsym Mod4+h focus left
        bindsym Mod4+i scratchpad show
        bindsym Mod4+j focus down
        bindsym Mod4+k focus up
        bindsym Mod4+l focus right
        bindsym Mod4+minus scratchpad show
        bindsym Mod4+o exec ${lib.getExe pkgs.fuzzel} --launch-prefix='${lib.getExe pkgs.uwsm} app --'
        bindsym Mod4+p sticky toggle
        bindsym Mod4+r mode resize
        bindsym Mod4+s layout stacking
        bindsym Mod4+space floating toggle
        bindsym Mod4+v splitv
        bindsym Mod4+w layout tabbed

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

        mode "resize" {
          bindsym Down resize grow height 10 px
          bindsym Escape mode default
          bindsym Left resize shrink width 10 px
          bindsym Return mode default
          bindsym Right resize grow width 10 px
          bindsym Up resize shrink height 10 px
          bindsym h resize shrink width 10 px
          bindsym j resize grow height 10 px
          bindsym k resize shrink height 10 px
          bindsym l resize grow width 10 px
        }


        set $my_cursor macOS
        set $my_cursor_size 24

        seat "*" xcursor_theme $my_cursor $my_cursor_size
        exec_always ${syncTheme}

        exec "${pkgs.dbus}/bin/dbus-update-activation-environment --systemd DISPLAY WAYLAND_DISPLAY SWAYSOCK XDG_CURRENT_DESKTOP XDG_SESSION_TYPE XDG_SESSION_ID; ${lib.getExe pkgs.uwsm} finalize SWAYSOCK XDG_CURRENT_DESKTOP XDG_SESSION_TYPE XDG_SESSION_ID; systemctl --user start sway-session.target"

        assign [app_id="google-chrome"] 1
        assign [app_id="org.telegram.desktop"] 3
        for_window [app_id="org.telegram.desktop" title="^TelegramDesktop$"] floating enable
        for_window [title="Feishu Meetings"] floating enable

        exec uwsm app -- google-chrome-stable
        exec uwsm app -- Telegram

        workspace "10" output "HDMI-A-1"
        titlebar_border_thickness 0
        titlebar_padding 1
      '';
    in
    {
      my = {
        packages = with pkgs; [
          swaybg
          wl-clipboard
          vertere
          wireplumber
          swayimg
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
        config."sway/config" = pkgs.writeText "sway-config" swayConfig;
      };

      environment.sessionVariables = {
        NIXOS_OZONE_WL = "1";
        QT_QPA_PLATFORMTHEME = "gtk3";
        WLR_RENDERER = "vulkan";
        XCURSOR_THEME = "macOS";
        XCURSOR_SIZE = "24";
      };

      programs = {
        gpu-screen-recorder.enable = true;
        sway = {
          enable = true;
          package = pkgs.local.sway;
          wrapperFeatures.gtk = true;
          xwayland.enable = true;
        };
        uwsm = {
          enable = true;
          waylandCompositors.sway = {
            prettyName = "sway";
            comment = "Sway compositor managed by UWSM";
            binPath = "/run/current-system/sw/bin/sway";
          };
        };
      };

      services.speechd.enable = false;

      # Prevent systemd from tearing down the whole Sway session if an un-scoped
      # child process inside wayland-wm@*.service hits OOM.
      systemd.user.services."wayland-wm@".serviceConfig.OOMPolicy = "continue";

      # oo7's pam_oo7 (0.6.0) forks during pam_open_session to unlock the keyring
      # and collides with util-linux login's child reaping (waitpid -> ECHILD),
      # which tears down the freshly-opened tty session -> instant auto-logout.
      # Use gnome-keyring instead: its PAM module unlocks the keyring on login
      # without that fork/wait collision.
      services.gnome.gnome-keyring.enable = true;
      security.pam.services.login.enableGnomeKeyring = true;
      security.pam.services.greetd.enableGnomeKeyring = true;
      services.greetd = {
        enable = true;
        useTextGreeter = true;
        settings.default_session = {
          command = lib.concatStringsSep " " [
            (lib.getExe pkgs.tuigreet)
            "--time"
            "--asterisks"
            "--user ${config.my.name}"
            "--cmd '${lib.getExe pkgs.uwsm} start -F -- /run/current-system/sw/bin/sway'"
          ];
          user = "greeter";
        };
      };
      # gcr provides the gcr-prompter used for unlock/confirm dialogs.
      services.dbus.packages = [ pkgs.gcr_4 ];
    };
}
