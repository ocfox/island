{
  lib,
  sources,
  buildNpmPackage,
  fetchFromGitHub,
}:

buildNpmPackage {
  pname = "conbord";
  inherit (sources.conbord) version;

  src = fetchFromGitHub sources.conbord.src;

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
