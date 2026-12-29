{
  lib,
  sources,
  fetchFromGitHub,
  buildGoModule,
  buildNpmPackage,
  nodejs_24,
  makeWrapper,
  ffmpeg-headless,
}:
let
  src = fetchFromGitHub sources.radio.src;

  radio-web = buildNpmPackage {
    pname = "radio-web";
    inherit (sources.radio) version;
    src = "${src}/web";
    nodejs = nodejs_24;
    npmDepsHash = "sha256-ia9l4SX8ldqRCBxKpVfJG/B/cXfkMJFKvJAxtZR646g=";
    installPhase = ''
      runHook preInstall
      cp -r ../dist $out
      runHook postInstall
    '';
  };
in
buildGoModule {
  pname = "radio";
  inherit (sources.radio) version;
  inherit src;

  vendorHash = "sha256-3HTVThsmr9vZeqh8BdpZO72vHUn5bZVvxOyOLwjTVk0=";

  ldflags = [
    "-s"
    "-w"
  ];

  env.CGO_ENABLED = 0;

  preBuild = ''
    rm -rf dist
    cp -r ${radio-web} dist
  '';

  nativeBuildInputs = [ makeWrapper ];

  postInstall = ''
    wrapProgram $out/bin/radio \
      --prefix PATH : ${lib.makeBinPath [ ffmpeg-headless ]}
  '';

  meta = {
    description = "Private Telegram MTProto-backed M3E music radio with live chat";
    homepage = "https://github.com/ocfox/radio";
    mainProgram = "radio";
  };
}
