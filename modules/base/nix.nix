{ inputs, ... }:
{
  flake.modules.nixos.nix =
    { pkgs, config, ... }:
    {
      nix = {
        registry = {
          nixpkgs.flake = inputs.nixpkgs;
        };

        channel.enable = false;

        gc = {
          automatic = true;
          options = "--delete-older-than 30d";
          dates = "Sun 14:00";
        };
        optimise.automatic = true;
        buildLogRetention = "30d";

        settings = {
          experimental-features = [
            "nix-command"
            "flakes"
            "ca-derivations"
            "dynamic-derivations"
            "pipe-operators"
            "cgroups"
            "auto-allocate-uids"
            "blake3-hashes"
            "git-hashing"
            "verified-fetches"
          ];
          use-cgroups = true;
          auto-allocate-uids = true;
          use-xdg-base-directories = true;
          http-connections = 50;
          keep-outputs = true;
          keep-derivations = true;

          trusted-users = [ config.my.name ];
          warn-dirty = false;

          substituters = [
            "https://cache.nixos.org"
            "https://oc.cachix.org"
          ];
          trusted-public-keys = [
            "cache.nixos.org-1:6NCHdD59X431o0gWypbMrAURkbJ16ZPMQFGspcDShjY="
            "oc.cachix.org-1:HlK6/yxAithjAXT2xEPSuegWxgQwtlDPM3twEVcAdco="
          ];

          nix-path = [ "nixpkgs=${inputs.nixpkgs}" ];
        };
      };

      services.angrr = {
        enable = true;
        period = "14d";
      };
    };
}
