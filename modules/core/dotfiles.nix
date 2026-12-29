{
  flake.modules.nixos.dotfiles =
    { lib, config, ... }:
    {
      options.my.config = lib.mkOption {
        type = with lib.types; attrsOf path;
        default = { };
        description = "Declarative dotfile management for the user, mapping directly to ~/.config/";
      };

      config.systemd.tmpfiles.settings."10-dotfiles" =
        let
          user = config.my.name;
          home = config.my.home;
          configRoot = "${home}/.config";
          parentDirs =
            path:
            let
              parent = dirOf path;
            in
            if parent == configRoot || parent == home || parent == "/" || parent == "." then
              [ ]
            else
              [ parent ] ++ parentDirs parent;
          baseDir = {
            ${configRoot}.d = {
              inherit user;
              group = "users";
            };
          };
          rules =
            config.my.config
            |> lib.mapAttrsToList (
              key: source:
              let
                targetPath = "${configRoot}/${key}";
                dirRules =
                  parentDirs targetPath
                  |> map (dir: {
                    ${dir}.d = {
                      inherit user;
                      group = "users";
                    };
                  });
              in
              dirRules
              ++ [
                {
                  ${targetPath}."L+" = {
                    argument = "${source}";
                    inherit user;
                    group = "users";
                  };
                }
              ]
            )
            |> lib.flatten;
        in
        lib.mkMerge ([ baseDir ] ++ rules);
    };
}
