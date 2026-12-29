{
  self,
  inputs,
  config,
  withSystem,
  lib,
  ...
}:
let
  inherit (inputs.nixpkgs.lib) mapAttrs nixosSystem optional;
in
{
  options.hosts = lib.mkOption {
    type = lib.types.lazyAttrsOf (
      lib.types.submodule {
        options = {
          system = lib.mkOption { type = lib.types.str; };
          stateVersion = lib.mkOption { type = lib.types.str; };
          useCore = lib.mkOption {
            type = lib.types.bool;
            default = true;
          };
          useKix = lib.mkOption {
            type = lib.types.bool;
            default = true;
          };
          module = lib.mkOption { type = lib.types.deferredModule; };
        };
      }
    );
    default = { };
  };

  config.flake.nixosConfigurations = mapAttrs (
    name: host:
    withSystem host.system (
      { pkgs, ... }:
      nixosSystem {
        inherit pkgs;
        modules = [
          host.module
          { system.stateVersion = host.stateVersion; }
          {
            networking.hostName = name;
            nixpkgs.hostPlatform = host.system;
          }
        ]
        ++ optional host.useCore config.flake.modules.nixos.core
        ++ optional (host.useCore && host.useKix) {
          imports = [ self.kix.nixosModule ];
          systemd.tmpfiles.rules = [ "d /var/lib/kix 0700 root root -" ];
        };
      }
    )
  ) config.hosts;
}
