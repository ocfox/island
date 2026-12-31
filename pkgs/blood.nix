{
  lib,
  sources,
  stdenv,
  fetchurl,
  autoPatchelfHook,
  makeWrapper,
  clang,
  lld,
}:

let
  srcInfo =
    sources.blood.${stdenv.hostPlatform.system}
      or (throw "unsupported architecture for blood: ${stdenv.hostPlatform.system}");
  runtimeTools = [
    clang
    lld
  ];
in
stdenv.mkDerivation {
  pname = "blood";
  version = lib.removePrefix "v" sources.blood.version;

  src = fetchurl {
    inherit (srcInfo) url hash;
  };

  dontUnpack = true;
  dontStrip = true;

  nativeBuildInputs = [
    autoPatchelfHook
    makeWrapper
  ];

  installPhase = ''
    runHook preInstall
    mkdir -p "$out/lib/blood" "$out/bin" "$out/share"
    tar -xzf "$src" -C "$out/lib/blood"
    chmod +x "$out/lib/blood/blood" "$out/lib/blood/blood-dev"

    for bin in blood blood-dev; do
      makeWrapper "$out/lib/blood/$bin" "$out/bin/$bin" \
        --set-default BLOOD_TOOLCHAIN local \
        --set-default BLOOD_CC "${clang}/bin/clang" \
        --prefix PATH : "${lib.makeBinPath runtimeTools}"
    done

    ln -s "$out/lib/blood/share" "$out/share/blood"
    runHook postInstall
  '';

  meta = {
    description = "Prebuilt Blood systems programming language toolchain";
    homepage = "https://github.com/anomalyco/blood";
    mainProgram = "blood";
    platforms = [ "x86_64-linux" ];
  };
}
