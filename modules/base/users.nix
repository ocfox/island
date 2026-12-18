{ self, ... }:
{
  flake.modules.nixos.users =
    { lib, config, ... }:
    {
      options = {
        my.name = lib.mkOption {
          type = lib.types.str;
          default = "ib";
          description = "The primary user for this configuration.";
        };

        my.home = lib.mkOption {
          type = lib.types.str;
          default = "/home/${config.my.name}";
          description = "Home directory of the primary user.";
        };

        my.packages = lib.mkOption {
          type = with lib.types; listOf package;
          default = [ ];
          description = "A list of packages to be installed for the primary user.";
        };
      };

      config = {
        users.users.${config.my.name} = {
          isNormalUser = true;
          group = "users";
          uid = 1000;
          hashedPassword = "$6$jVI2tdENaEqUyZGh$rni.joO5US9t9RYM9wlIvia4L1YOObs44Kt3gBcooBJTeSFGyEorciM2CrKMEnzbojpi1KgPPe256i5Q46N1d0";
          openssh.authorizedKeys = {
            keys = [
              "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIHysCjoqwXAumW+cUCcFZDpC9yLx3Jh7x5du7r21fPE4"
              "sk-ssh-ed25519@openssh.com AAAAGnNrLXNzaC1lZDI1NTE5QG9wZW5zc2guY29tAAAAIHnLWTS5/vPyPFY+tCVYn3Ejf3NQpQzcGnWLQTyE7lbzAAAAC3NzaDpwYXNzZm94 ssh:passfox"
            ];
            keyFiles = [ "${self}/secrets/ssh/ib@gallery.pub" ];
          };
          extraGroups = [
            "adbusers"
            "wheel"
            "podman"
            "seat"
            "realtime"
            "dialout"
            "libvirtd"

          ];
          packages = config.my.packages;
        };

        users = {
          mutableUsers = false;
          users = {
            root.isSystemUser = true;
            root.hashedPassword = "$6$jVI2tdENaEqUyZGh$rni.joO5US9t9RYM9wlIvia4L1YOObs44Kt3gBcooBJTeSFGyEorciM2CrKMEnzbojpi1KgPPe256i5Q46N1d0";
          };
        };

        services.userborn.enable = true;
      };
    };
}
