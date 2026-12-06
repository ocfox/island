{
  fetchurl,
  stdenvNoCC,
  unzip,
}:

stdenvNoCC.mkDerivation {
  pname = "harmonyos-sans";
  version = "2025-04-15";

  src = fetchurl {
    url = "https://developer.huawei.com/images/download/next/HarmonyOS-Sans.zip";
    hash = "sha256-un3fcfxN7jOnFwhpVkrXbUIaLtXFjlqsmlc8OZRe9lQ=";
  };

  nativeBuildInputs = [ unzip ];

  dontUnpack = true;

  installPhase = ''
    runHook preInstall

    unzip -q "$src" "HarmonyOS Sans/*" -x "__MACOSX/*" -d .
    find "HarmonyOS Sans" -type f -name "*.ttf" -exec install -Dm444 -t "$out/share/fonts/truetype" {} +

    runHook postInstall
  '';

  meta = {
    description = "HarmonyOS Sans typeface family by Huawei";
    homepage = "https://developer.huawei.com/consumer/en/doc/design-guides/font-0000001828772001";
  };
}
