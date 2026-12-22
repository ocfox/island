{
  lib,
  stdenv,
  fetchurl,
  autoPatchelfHook,
}:

let
  version = "0.1.1+3";
  assetVersion = "0.1.1.3";
in
stdenv.mkDerivation {
  pname = "concord";
  inherit version;

  src = fetchurl {
    url = "https://github.com/concord-net/concord/releases/download/v${lib.replaceStrings [ "+" ] [ "%2B" ] version}/concord-v${assetVersion}-x86_64-unknown-linux-gnu";
    hash = "sha256-mUlMji5jt/+uF1FHfdXqFXXjKQd3vogkCJmYzUysk2k=";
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
