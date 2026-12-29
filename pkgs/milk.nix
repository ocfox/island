{
  lib,
  sources,
  fetchFromGitHub,
  rustPlatform,
  pkg-config,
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
    libjxl
  ];

  meta = {
    description = "Sway-focused Wayland HDR screenshot utility written in Rust";
    homepage = "https://github.com/ocfox/milk";
    mainProgram = "milk";
  };
}
