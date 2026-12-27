{
  lib,
  buildGoModule,
  makeWrapper,
  libnotify,
}:

buildGoModule {
  pname = "lived";
  version = "0.1.0";

  src = lib.fileset.toSource {
    root = ./.;
    fileset = lib.fileset.difference ./. ./package.nix;
  };

  vendorHash = "sha256-WUTGAYigUjuZLHO1YpVhFSWpvULDZfGMfOXZQqVYAfs=";

  env.CGO_ENABLED = 0;

  nativeBuildInputs = [ makeWrapper ];

  postInstall = ''
    wrapProgram $out/bin/lived \
      --prefix PATH : ${
        lib.makeBinPath [
          libnotify
        ]
      }
  '';

  meta = {
    description = "Personal desktop presence, Spotify MPRIS, Wayland idle, and activity metrics daemon";
    mainProgram = "lived";
  };
}
