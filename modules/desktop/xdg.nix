{
  flake.modules.nixos.xdg =
    {
      pkgs,
      lib,
      config,
      ...
    }:
    {
      # my.packages = [ pkgs.sioyek ];

      # ~/.config/<desktop>-mimeapps.list outranks ~/.config/mimeapps.list, so apps
      # writing the latter can no longer override what is declared here.
      my.config."sway-mimeapps.list" = config.environment.etc."xdg/mimeapps.list".source;

      xdg = {
        directories.enable = true;
        terminal-exec.enable = true;
        terminal-exec.settings.default = [ "foot.desktop" ];
        mime = {
          enable = true;
          defaultApplications =
            let
              associate = desktop: mimes: lib.genAttrs mimes (_: lib.toList desktop);
            in
            {
              "x-scheme-handler/discord" = [ "vesktop.desktop" ];
              "x-scheme-handler/claude-cli" = [ "claude-code-url-handler.desktop" ];
              "inode/directory" = [ "org.gnome.Nautilus.desktop" ];
            }
            // associate "org.telegram.desktop.desktop" [
              "x-scheme-handler/tg"
              "x-scheme-handler/ton"
              "x-scheme-handler/tonsite"
            ]
            // associate "org.qbittorrent.qBittorrent.desktop" [
              "x-scheme-handler/magnet"
              "application/x-bittorrent"
            ]
            // associate "Helix.desktop" [
              "text/plain"
              "text/markdown"
            ]
            // associate "swayimg.desktop" [
              "image/png"
              "image/jpeg"
              "image/gif"
              "image/webp"
              "image/avif"
              "image/heif"
              "image/jxl"
              "image/bmp"
              "image/tiff"
              "image/svg+xml"
            ]
            // associate "mpv.desktop" [
              "video/mp4"
              "video/x-matroska"
              "video/webm"
              "video/quicktime"
              "video/x-msvideo"
              "video/mp2t"
              "audio/mpeg"
              "audio/mp4"
              "audio/flac"
              "audio/ogg"
              "audio/opus"
              "audio/wav"
              "audio/x-wav"
              "audio/aac"
              "audio/webm"
            ]
            // associate "google-chrome.desktop" [
              "x-scheme-handler/unknown"
              "x-scheme-handler/about"
              "x-scheme-handler/http"
              "x-scheme-handler/https"
              "x-scheme-handler/google-chrome"
              "x-scheme-handler/mailto"
              "text/html"
              "application/xhtml+xml"
              "application/pdf"
              "application/x-extension-htm"
              "application/x-extension-html"
              "application/x-extension-shtml"
              "application/x-extension-xhtml"
              "application/x-extension-xht"
            ];
        };
        portal = {
          enable = true;
          wlr.enable = true;
          extraPortals = [ pkgs.xdg-desktop-portal-gtk ];
          config.common = {
            default = [ "gtk" ];
            "org.freedesktop.impl.portal.ScreenCast" = [ "wlr" ];
            "org.freedesktop.impl.portal.Screenshot" = [ "wlr" ];
          };
        };
      };
    };
}
