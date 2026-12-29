{
  lib,
  stdenv,
  sources,
  appimageTools,
  fetchurl,
}:
let
  pname = "lichii";
  inherit (sources.lichii) version;

  src = fetchurl (
    sources.lichii.${stdenv.hostPlatform.system}
      or (throw "unsupported architecture for lichii: ${stdenv.hostPlatform.system}")
  );

  appimageContents = appimageTools.extract {
    inherit pname version src;
  };
in
appimageTools.wrapType2 {
  inherit pname version src;

  extraInstallCommands = ''
    install -Dm444 ${appimageContents}/io.github.zortos293.lichii.desktop \
      $out/share/applications/io.github.zortos293.lichii.desktop
    cp -r ${appimageContents}/usr/share/icons $out/share/
  '';

  passthru = {
    inherit appimageContents;
  };

  meta = {
    description = "Experimental Nintendo Switch and Switch 2 emulator";
    homepage = "https://github.com/zortos293/Lichii";
    license = lib.licenses.gpl3Plus;
    mainProgram = "lichii";
    platforms = [ "x86_64-linux" ];
  };
}
