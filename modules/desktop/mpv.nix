{
  flake.modules.nixos.mpv =
    {
      lib,
      pkgs,
      config,
      ...
    }:
    {
      my.packages = [
        (pkgs.mpv.override {
          scripts = with pkgs.mpvScripts; [
            uosc
            memo
          ];
        })
      ];

      my.config."mpv/mpv.conf" = pkgs.writeText "mpv.conf" (
        lib.generators.toKeyValue { } {
          vo = "gpu-next";
          gpu-api = "vulkan";
          hwdec = "vaapi";
          gpu-context = "waylandvk";
          cache = "yes";
          sub-auto = "fuzzy";
          target-colorspace-hint = "yes";
          save-position-on-quit = "yes";
        }
      );

      my.config."mpv/input.conf" = pkgs.writeText "input.conf" ''
        MBTN_RIGHT cycle pause
      '';
    };
}
