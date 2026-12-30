{
  lib,
  buildGoModule,
}:

buildGoModule {
  pname = "lived";
  version = "0.2.0";

  src = lib.fileset.toSource {
    root = ./.;
    fileset = lib.fileset.difference ./. ./package.nix;
  };

  vendorHash = "sha256-WUTGAYigUjuZLHO1YpVhFSWpvULDZfGMfOXZQqVYAfs=";

  env.CGO_ENABLED = 0;

  meta = {
    description = "Minimal Wayland idle, swaylock, and Spotify MPRIS presence daemon";
    mainProgram = "lived";
  };
}
