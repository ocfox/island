{
  flake.modules.nixos.fonts =
    { pkgs, ... }:
    {
      fonts = {
        enableDefaultPackages = false;
        fontDir.enable = true;
        fontconfig = {
          enable = true;
          antialias = true;

          defaultFonts = {
            emoji = [ "Noto Color Emoji" ];
            sansSerif = [
              "HarmonyOS Sans"
              "HarmonyOS Sans SC"
              "HarmonyOS Sans TC"
            ];
            serif = [
              "IBM Plex Serif"
              "Chiron Sung HK"
            ];
            monospace = [
              "BlexMono Nerd Font"
              "HarmonyOS Sans SC"
            ];
          };
        };

        packages = with pkgs; [
          local.harmonyos-sans
          (google-fonts.override {
            fonts = [
              "IBM Plex Serif"
              "Chiron Sung HK"
            ];
          })
          noto-fonts
          noto-fonts-color-emoji
          nerd-fonts.blex-mono
          dejavu_fonts
          liberation_ttf
        ];
      };
    };
}
