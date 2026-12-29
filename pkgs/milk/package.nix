{
  lib,
  rustPlatform,
  pkg-config,
  wayland,
  libjxl,
}:

rustPlatform.buildRustPackage {
  pname = "milk";
  version = "0.1.0";

  src = lib.fileset.toSource {
    root = ./.;
    fileset = lib.fileset.difference ./. (lib.fileset.maybeMissing ./target);
  };

  cargoLock = {
    lockFile = ./Cargo.lock;
  };

  nativeBuildInputs = [
    pkg-config
  ];

  buildInputs = [
    wayland
    libjxl
  ];

  postInstall = ''
    ln -s milk $out/bin/grim
  '';

  meta = {
    mainProgram = "milk";
  };
}
