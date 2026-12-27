{
  flake.modules.nixos.shell =
    {
      pkgs,
      config,
      ...
    }:
    let
      television = pkgs.television.overrideAttrs (old: {
        # Work around nixpkgs 0.15.9 expecting target/<triple>/assets/tv.1 when absent.
        postInstall = builtins.replaceStrings
          [ "installManPage target/x86_64-unknown-linux-gnu/assets/tv.1" ]
          [ ''tv_man=$(find target -name tv.1 -print -quit); if [ -n "$tv_man" ]; then installManPage "$tv_man"; fi'' ]
          (old.postInstall or "");
      });
      shellAliases = {
        j = "just";
        ls = "eza --icons=auto --hyperlink --color=always --color-scale=all --color-scale-mode=fixed --git --git-repos";
        la = "eza --icons=auto --hyperlink --color=always --color-scale=all --color-scale-mode=fixed --git --git-repos -la";
        l = "eza --icons=auto --hyperlink --color=always --color-scale=all --color-scale-mode=fixed --git --git-repos -lh";
        swc = "sudo nixos-rebuild switch --flake ${config.my.home}/island";
        off = "poweroff";
        g = "lazygit";
        "cd.." = "cd ..";
        fp = "fish --private";
        e = "exit";
        st = "sudo systemctl-tui";
        sc = "systemctl";
        scs = "systemctl status";
        scr = "systemctl restart";
        jc = "journalctl";
        ".." = "cd ..";
        "。。" = "cd ..";
        "..." = "cd ../..";
        "。。。" = "cd ../..";
        "...." = "cd ../../..";
        "。。。。" = "cd ../../..";
      };

      shellInit = ''
        fish_vi_key_bindings
        set -g fish_greeting
      '';
    in
    {
      users.users.${config.my.name}.shell = pkgs.fish;

      programs.git = {
        enable = true;
        config = {
          credential.helper = "store";
        };
      };

      programs.starship = {
        enable = true;
        settings = {
          add_newline = false;
          scan_timeout = 10;
          command_timeout = 1000;
          format = "$username$hostname$directory$git_branch$git_commit$git_state$git_status$nix_shell$cmd_duration$line_break$python$character";

          character = {
            success_symbol = "[>](white)";
            error_symbol = "[>](red)";
            vimcmd_symbol = "[<](green)";
            vimcmd_replace_one_symbol = "[<](purple)";
            vimcmd_replace_symbol = "[<](purple)";
            vimcmd_visual_symbol = "[<](yellow)";
          };

          hostname = {
            ssh_only = false;
            format = "[$hostname]($style) ";
            style = "green";
          };

          git_branch = {
            format = "[$branch]($style) ";
            style = "red";
          };

          git_commit = {
            format = "[$hash]($style) ";
            style = "purple";
            only_detached = false;
            tag_disabled = true;
          };

          git_status = {
            format = "[[(*$conflicted$untracked$modified$staged$renamed$deleted)](218) ($ahead_behind$stashed)]($style) ";
            style = "cyan";
            conflicted = "​";
            untracked = "​";
            modified = "​";
            staged = "​";
            renamed = "​";
            deleted = "​";
            stashed = "≡";
          };

          git_state = {
            format = "\\([$state( $progress_current/$progress_total)]($style)\\) ";
            style = "bright-black";
          };

          directory = {
            style = "cyan";
            truncation_length = 5;
            format = "[$path]($style) ";
          };

          cmd_duration = {
            format = "[$duration]($style)";
            style = "yellow";
          };
          python = {
            format = "[$virtualenv]($style)";
            style = "bright-black";
          };

          nix_shell = {
            format = "[$symbol$state( \\($name\\))]($style) ";
          };
        };
      };

      programs.television = {
        enable = true;
        package = television;
        enableFishIntegration = true;
      };
      my.config."television/cable" = "${television}/share/cable/unix";
      programs.zoxide.enable = true;

      programs.fish = {
        enable = true;
        useBabelfish = true;
        shellAliases = shellAliases;
        shellInit = shellInit;
      };

      my.packages = with pkgs; [
        bat
        eza
        fd
        just
        lazygit
        systemctl-tui
      ];
    };
}
