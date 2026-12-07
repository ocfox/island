{ lib, pkgs }:
with pkgs;
pkgs.writeShellScriptBin "macshot" ''
  set -euo pipefail
  tmpdir=$(${coreutils}/bin/mktemp -d)
  trap '${coreutils}/bin/rm -rf "$tmpdir"' EXIT

  src="$tmpdir/src.png"
  output="$tmpdir/output.png"
  file="$tmpdir/macshot.png"

  if ! ${lib.getExe local.grimshot} --notify save area "$src" >/dev/null 2>&1; then
    exit 0
  fi

  ${imagemagick}/bin/convert "$src" \
    \( +clone -alpha extract \
    -draw 'fill black polygon 0,0 0,8 8,0 fill white circle 8,8 8,0' \
    \( +clone -flip \) -compose Multiply -composite \
    \( +clone -flop \) -compose Multiply -composite \
    \) -alpha off -compose CopyOpacity -composite "$output"

  ${imagemagick}/bin/convert "$output" -bordercolor none -border 20 \
    \( +clone -background black -shadow 80x8+15+15 \) \
    +swap -background transparent -layers merge +repage "$file"

  ${wl-clipboard}/bin/wl-copy -t image/png < "$file"
  ${libnotify}/bin/notify-send "macshot copied"
''
