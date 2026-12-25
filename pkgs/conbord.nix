{
  lib,
  sources,
  stdenvNoCC,
  fetchurl,
  zstd,
}:

stdenvNoCC.mkDerivation {
  pname = "conbord";
  version = lib.removePrefix "v" sources.conbord.version;

  src = fetchurl {
    inherit (sources.conbord) url hash;
  };

  dontUnpack = true;

  nativeBuildInputs = [
    zstd
  ];

  installPhase = ''
    runHook preInstall
    mkdir -p $out
    tar --zstd -xf "$src" -C "$out"
    runHook postInstall
  '';

  meta = {
    description = "Lightweight Svelte 5 web dashboard for concord's Clash-compatible controller API";
    homepage = "https://github.com/ocfox/conbord";
    license = lib.licenses.mit;
    platforms = lib.platforms.all;
  };
}
