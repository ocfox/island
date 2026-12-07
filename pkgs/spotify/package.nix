{
  spotify,
  stdenv,
  symlinkJoin,
  makeWrapper,
  libxkbcommon,
}:
let
  xkbNullGuard = stdenv.mkDerivation {
    pname = "spotify-xkb-null-guard";
    version = "0.1.0";

    dontUnpack = true;

    buildInputs = [ libxkbcommon.dev ];

    buildPhase = ''
      runHook preBuild
      $CC -O2 -Wall -Wextra -Werror -fPIC -shared \
        ${./xkb-null-guard.c} -ldl -o libxkb_null_guard.so
      runHook postBuild
    '';

    installPhase = ''
      runHook preInstall
      install -Dm755 libxkb_null_guard.so $out/lib/libxkb_null_guard.so
      runHook postInstall
    '';
  };
in
symlinkJoin {
  name = "spotify-${spotify.version}";
  paths = [ spotify ];
  nativeBuildInputs = [ makeWrapper ];

  postBuild = ''
    rm -f $out/bin/spotify
    makeWrapper ${spotify}/bin/spotify $out/bin/spotify \
      --prefix LD_PRELOAD : "${xkbNullGuard}/lib/libxkb_null_guard.so"
  '';

  passthru = (spotify.passthru or { }) // {
    inherit xkbNullGuard;
  };
  meta = spotify.meta;
}
