{ lib, pkgs }:
let
  playerctl = lib.getExe pkgs.playerctl;
in
pkgs.writeShellScript "player-metadata" ''
  artist="$(${playerctl} metadata artist 2>/dev/null || true)"
  title="$(${playerctl} metadata title 2>/dev/null || true)"
  if [ -n "$artist" ] && [ -n "$title" ]; then
    printf '%s - %s\n' "$artist" "$title"
  elif [ -n "$title" ]; then
    printf '%s\n' "$title"
  fi
''
