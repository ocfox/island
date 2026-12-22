{
  lib,
  sources,
  stdenv,
  fetchurl,
  autoPatchelfHook,
}:

let
  srcInfo = sources.concord.${stdenv.hostPlatform.system};
in
stdenv.mkDerivation {
  pname = "concord";
  version = lib.removePrefix "v" sources.concord.version;

  src = fetchurl {
    inherit (srcInfo) url hash;
  };

  dontUnpack = true;

  nativeBuildInputs = [
    autoPatchelfHook
  ];

  buildInputs = [
    stdenv.cc.cc.lib
  ];

  installPhase = ''
    runHook preInstall
    install -Dm755 $src $out/bin/concord
    runHook postInstall
  '';

  meta = {
    description = "Modular Rust proxy core compatible with Clash profiles and ShadowQUIC";
    homepage = "https://github.com/concord-net/concord";
    license = lib.licenses.gpl3Only;
    mainProgram = "concord";
    platforms = [ "x86_64-linux" ];
  };
}
