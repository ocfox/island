{
  lib,
  sources,
  fetchFromGitHub,
  rustPlatform,
  pkg-config,
  wayland,
  libjxl,
}:
let
  src = fetchFromGitHub sources.milk.src;
in
rustPlatform.buildRustPackage {
  pname = "milk";
  inherit (sources.milk) version;
  inherit src;

  cargoLock.lockFile = "${src}/Cargo.lock";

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
    description = "Wayland screenshot tool (grim replacement) written in Rust";
    homepage = "https://github.com/ocfox/milk";
    mainProgram = "milk";
  };
}
