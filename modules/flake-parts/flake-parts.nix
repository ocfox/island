{ self, inputs, lib, ... }:
let
  sources = builtins.fromJSON (builtins.readFile (self + "/pkgs/sources.json"));
in
{
  imports = [ inputs.flake-parts.flakeModules.modules ];

  perSystem =
    {
      system,
      pkgs,
      ...
    }:
    {
      _module.args.pkgs = import inputs.nixpkgs {
        inherit system;
        config = {
          allowUnfree = true;
        };
        overlays = [
          self.overlays.default
        ];
      };
      packages = lib.filterAttrs (_: pkg: lib.meta.availableOn pkgs.stdenv.hostPlatform pkg) pkgs.local;
    };

  flake = {
    overlays.default = final: _prev: {
      local = lib.packagesFromDirectoryRecursive {
        callPackage = lib.callPackageWith (final // { inherit sources; });
        directory = self + "/pkgs";
      };
    };
  };
}
