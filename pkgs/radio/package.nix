{
  lib,
  buildGoModule,
  buildNpmPackage,
  nodejs_24,
  makeWrapper,
  ffmpeg-headless,
}:
let
  radio-web = buildNpmPackage {
    pname = "radio-web";
    version = "0.1.0";
    src = ./web;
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
  version = "0.1.0";

  src = lib.fileset.toSource {
    root = ./.;
    fileset = lib.fileset.unions [
      ./go.mod
      ./go.sum
      ./auth.go
      ./buffer.go
      ./main.go
      ./mtproto.go
      ./player.go
      ./radio_test.go
      ./server.go
      ./stations.go
      ./store.go
    ];
  };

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
    mainProgram = "radio";
  };
}
