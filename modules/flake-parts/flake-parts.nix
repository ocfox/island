{
  self,
  inputs,
  config,
  lib,
  ...
}:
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
      packages =
        (pkgs.local |> lib.filterAttrs (_: lib.meta.availableOn pkgs.stdenv.hostPlatform))
        // lib.optionalAttrs (system == "x86_64-linux") {
          mini-iso = self.nixosConfigurations.mini.config.system.build.isoImage;
        };
      checks = lib.optionalAttrs (system == "x86_64-linux") {
        hosts-eval = pkgs.runCommandLocal "hosts-eval" { } ''
          mkdir -p $out
          ${lib.concatMapStringsSep "\n" (
            name:
            "printf '%s\\n' ${
              lib.escapeShellArg (
                builtins.unsafeDiscardStringContext
                  self.nixosConfigurations.${name}.config.system.build.toplevel.drvPath
              )
            } > $out/${name}"
          ) (builtins.attrNames self.nixosConfigurations)}
        '';
      };
    };

  flake = {
    overlays.default = final: prev: {
      vmTools = prev.vmTools.override {
        kernelImage = "bzImage";
      };
      local = lib.packagesFromDirectoryRecursive {
        callPackage = lib.callPackageWith (
          final
          // {
            inherit sources;
            cloudModules = config.island.cloudKernelModules.ramStage;
          }
        );
        directory = self + "/pkgs";
      };
    };
  };
}
