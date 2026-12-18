{ config, ... }:
let
  inherit (config.flake.modules.nixos) starship;
in
{
  flake.modules.nixos.shell =
    {
      pkgs,
      lib,
      config,
      ...
    }:
    let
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

      fishPackages = with pkgs; [
        bat
        eza
        fd
        just
        systemctl-tui
      ];
    in
    {
      imports = [ starship ];

      users.users.${config.my.name}.shell = pkgs.fish;

      programs.television = {
        enable = true;
        enableFishIntegration = true;
      };
      my.config."television/cable" = "${pkgs.television}/share/cable/unix";
      programs.zoxide.enable = true;

      programs.fish = {
        enable = true;
        useBabelfish = true;
        shellAliases = shellAliases;
        shellInit = shellInit;
      };

      my.packages = fishPackages;
    };
}
