{
  lib,
  buildGoModule,
}:

buildGoModule {
  pname = "deployd";
  version = "0.1.0";

  src = lib.fileset.toSource {
    root = ./.;
    fileset = lib.fileset.difference ./. ./package.nix;
  };

  vendorHash = null;
  env.CGO_ENABLED = 0;

  meta = {
    description = "Minimal HMAC-authenticated NixOS push deploy daemon";
    mainProgram = "deployd";
  };
}
