{ self, inputs, withSystem, ... }:
{
  imports = [ inputs.flake-parts.flakeModules.modules ];

  perSystem =
    {
      system,
      config,
      lib,
      pkgs,
      ...
    }:
    {
      _module.args.pkgs = import inputs.nixpkgs {
        inherit system;
        config = {
          allowUnfreePredicate = _pkg: true;
        };
        overlays = [
          self.overlays.default
        ];
      };
      packages = lib.filterAttrs (_: pkg: lib.meta.availableOn pkgs.stdenv.hostPlatform pkg) (
        lib.packagesFromDirectoryRecursive {
          callPackage = lib.callPackageWith (
            pkgs
            // {
              sources = builtins.fromJSON (builtins.readFile (self + "/pkgs/sources.json"));
            }
          );
          directory = self + "/pkgs";
        }
      );
    };

  flake = {
    overlays.default =
      _final: prev:
      withSystem prev.stdenv.hostPlatform.system (
        { config, ... }:
        {
          local = config.packages;
        }
      );
  };
}
