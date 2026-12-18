{ self, inputs, lib, ... }:
let
  sources = self + "/pkgs/sources.json" |> builtins.readFile |> builtins.fromJSON;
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
      packages = pkgs.local |> lib.filterAttrs (_: lib.meta.availableOn pkgs.stdenv.hostPlatform);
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
