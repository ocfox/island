{
  lib,
  stdenv,
  odin,
}:
stdenv.mkDerivation {
  pname = "m220";
  version = "0.2.0";
  src = lib.fileset.toSource {
    root = ./.;
    fileset = lib.fileset.difference ./. ./package.nix;
  };

  nativeBuildInputs = [ odin ];

  buildPhase = ''
    runHook preBuild
    odin build m220.odin -file -out:m220 -o:size
    runHook postBuild
  '';

  installPhase = ''
    runHook preInstall
    install -Dm755 m220 $out/bin/m220
    install -Dm644 60-m220.rules $out/lib/udev/rules.d/60-m220.rules
    runHook postInstall
  '';

  meta.mainProgram = "m220";
}
