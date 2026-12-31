{
  lib,
  sources,
  fetchFromGitHub,
  rustPlatform,
  pkg-config,
  installShellFiles,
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
    installShellFiles
  ];

  buildInputs = [
    libjxl
  ];

  postInstall = ''
    installManPage doc/milk.1
    installShellCompletion --cmd milk \
      --bash completions/milk.bash \
      --fish completions/milk.fish
  '';

  meta = {
    description = "Sway-focused Wayland HDR screenshot utility written in Rust";
    homepage = "https://github.com/ocfox/milk";
    mainProgram = "milk";
  };
}
