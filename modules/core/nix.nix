{
  flake.modules.nixos.nix =
    { lib, config, ... }:
    {
      nix = {
        channel.enable = lib.mkDefault false;

        gc = {
          automatic = lib.mkDefault true;
          options = lib.mkDefault "--delete-older-than 30d";
          dates = lib.mkDefault "Sun 14:00";
        };
        optimise.automatic = lib.mkDefault true;
        buildLogRetention = lib.mkDefault "30d";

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
          keep-outputs = lib.mkDefault true;
          keep-derivations = lib.mkDefault true;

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
        };
      };

      services.angrr = {
        enable = lib.mkDefault true;
        period = lib.mkDefault "14d";
      };
    };
}
