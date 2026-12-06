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
              "IBM Plex Sans"
              "IBM Plex Sans SC"
              "IBM Plex Sans TC"
              "IBM Plex Sans JP"
              "IBM Plex Sans KR"
            ];
            serif = [
              "IBM Plex Serif"
              "Noto Serif CJK SC"
              "Noto Serif CJK TC"
              "Noto Serif CJK JP"
              "Noto Serif CJK KR"
            ];
            monospace = [
              "BlexMono Nerd Font"
              "IBM Plex Sans SC"
            ];
          };

          localConf = ''
            <?xml version="1.0"?>
            <!DOCTYPE fontconfig SYSTEM "urn:fontconfig:fonts.dtd">
            <fontconfig>
              <match target="pattern">
                <test name="family"><string>serif</string></test>
                <test name="lang" compare="contains"><string>zh-tw</string></test>
                <edit name="family" mode="prepend" binding="same">
                  <string>IBM Plex Serif</string>
                  <string>Noto Serif CJK TC</string>
                </edit>
              </match>
              <match target="pattern">
                <test name="family"><string>serif</string></test>
                <test name="lang" compare="contains"><string>ja</string></test>
                <edit name="family" mode="prepend" binding="same">
                  <string>IBM Plex Serif</string>
                  <string>Noto Serif CJK JP</string>
                </edit>
              </match>
              <match target="pattern">
                <test name="family"><string>serif</string></test>
                <test name="lang" compare="contains"><string>ko</string></test>
                <edit name="family" mode="prepend" binding="same">
                  <string>IBM Plex Serif</string>
                  <string>Noto Serif CJK KR</string>
                </edit>
              </match>
            </fontconfig>
          '';
        };

        packages = with pkgs; [
          (ibm-plex.override {
            families = [
              "sans"
              "sans-sc"
              "sans-tc"
              "sans-jp"
              "sans-kr"
              "serif"
              "math"
            ];
          })
          noto-fonts
          noto-fonts-cjk-serif
          noto-fonts-color-emoji
          nerd-fonts.blex-mono
          dejavu_fonts
          liberation_ttf
        ];
      };
    };
}
