{
  lib,
  buildNpmPackage,
  fetchFromGitHub,
}:

buildNpmPackage {
  pname = "conbord";
  version = "0-unstable-2026-12-23";

  src = fetchFromGitHub {
    owner = "ocfox";
    repo = "conbord";
    rev = "634902db67d5d430d231815740f9eedd0cb8188e";
    hash = "sha256-7HUerBFZHXYnIkSakh8TdGZ0/7630qUG3HYhwmIi5Wg=";
  };

  npmDepsHash = "sha256-0E4XLi0zu9wD/EoWJ99pfrWiM7PSsPvdQiOiGI+i9ik=";

  installPhase = ''
    runHook preInstall
    mkdir -p $out
    cp -r dist/. $out/
    runHook postInstall
  '';

  meta = {
    description = "Lightweight Svelte 5 web dashboard for concord's Clash-compatible controller API";
    homepage = "https://github.com/ocfox/conbord";
    license = lib.licenses.mit;
    platforms = lib.platforms.all;
  };
}
