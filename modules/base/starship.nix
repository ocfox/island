{
  flake.modules.nixos.starship = {
    programs.starship = {
      enable = true;
      settings = {
        add_newline = false;

        scan_timeout = 10;

        command_timeout = 1000;

        format = "$username$hostname$directory$git_branch$git_commit$git_status$nix_shell$cmd_duration$line_break$python$character";

        right_format = "$time";

        directory.style = "cyan";

        character = {
          success_symbol = "[>](white)";
          error_symbol = "[>](red)";
          vicmd_symbol = "[<](green)";
          vimcmd_replace_one_symbol = "[<](purple)";
          vimcmd_replace_symbol = "[<](purple)";
          vimcmd_visual_symbol = "[<](yellow)";
        };

        hostname = {
          ssh_only = false;
          format = "[$hostname]($style) ";
          style = "green";
        };

        # custom.shpool = {
        #   when = "test -n \"$SHPOOL_SESSION_NAME\"";
        #   command = "echo $SHPOOL_SESSION_NAME";
        #   format = "[> $output]($style) ";
        #   style = "#91AD70";
        # };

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

        time = {
          disabled = false;
          format = "[$time]($style)";
          time_format = "%H時%M分";
          style = "bold yellow";
        };

        nix_shell = {
          format = "[$symbol$state( \\($name\\))]($style) ";
        };
      };
    };

  };
}
