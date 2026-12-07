{
  flake.modules.nixos.fonts =
    { pkgs, ... }:
    let
      mkLangMatch =
        family: lang: fallbacks:
        ''
          <match target="pattern">
            <test name="family"><string>${family}</string></test>
            <test name="lang" compare="contains"><string>${lang}</string></test>
            <edit name="family" mode="prepend" binding="same">
              ${pkgs.lib.concatMapStringsSep "\n      " (f: "<string>${f}</string>") fallbacks}
            </edit>
          </match>
        '';

      cjkLangs = [
        {
          lang = "zh-tw";
          suffix = "TC";
        }
        {
          lang = "ja";
          suffix = "JP";
        }
        {
          lang = "ko";
          suffix = "KR";
        }
      ];
    in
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
              "Google Sans Flex Rounded"
              "Noto Sans"
              "Noto Sans CJK SC"
              "Noto Sans CJK TC"
              "Noto Sans CJK JP"
              "Noto Sans CJK KR"
            ];
            serif = [
              "Noto Serif"
              "Noto Serif CJK SC"
              "Noto Serif CJK TC"
              "Noto Serif CJK JP"
              "Noto Serif CJK KR"
            ];
            monospace = [
              "BlexMono Nerd Font"
              "Noto Sans CJK SC"
            ];
          };

          localConf = ''
            <?xml version="1.0"?>
            <!DOCTYPE fontconfig SYSTEM "urn:fontconfig:fonts.dtd">
            <fontconfig>
            ${pkgs.lib.concatMapStrings (
              { lang, suffix }:
              mkLangMatch "sans-serif" lang [
                "Google Sans Flex Rounded"
                "Noto Sans"
                "Noto Sans CJK ${suffix}"
              ]
              + mkLangMatch "serif" lang [
                "Noto Serif"
                "Noto Serif CJK ${suffix}"
              ]
            ) cjkLangs}
            </fontconfig>
          '';
        };

        packages = with pkgs; [
          local.google-sans
          noto-fonts
          noto-fonts-cjk-sans
          noto-fonts-cjk-serif
          noto-fonts-color-emoji
          nerd-fonts.blex-mono
          dejavu_fonts
          liberation_ttf
        ];
      };
    };
}
