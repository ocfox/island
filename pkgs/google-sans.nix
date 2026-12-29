{
  fetchurl,
  lib,
  python3,
  stdenvNoCC,
}:

let
  rev = "5bb28733cec313b63fbd415b574b5ae35c8aa8b8";
  baseUrl = "https://raw.githubusercontent.com/google/fonts/${rev}/ofl";

  fonts = [
    {
      name = "GoogleSans.ttf";
      url = "${baseUrl}/googlesans/GoogleSans%5BGRAD%2Copsz%2Cwght%5D.ttf";
      hash = "sha256-0Kh9g1qUS4tA0OgqVlG7WauXuTairu1ZRutX57KjqQo=";
    }
    {
      name = "GoogleSans-Italic.ttf";
      url = "${baseUrl}/googlesans/GoogleSans-Italic%5BGRAD%2Copsz%2Cwght%5D.ttf";
      hash = "sha256-tmYqvSExytGySHUBSafytkT4cevMmvf+TNETXNKQttE=";
    }
    {
      name = "GoogleSansFlex.ttf";
      url = "${baseUrl}/googlesansflex/GoogleSansFlex%5BROND%2Copsz%2Cslnt%2Cwdth%2Cwght%5D.ttf";
      hash = "sha256-qax3B5iFfV6KxZPO1Csi5Ap8CM7Jgxn5Kw7Mwng6d7o=";
    }
  ];

  makeRounded = ''
    from fontTools.ttLib import TTFont, newTable
    from fontTools.ttLib.tables import otTables
    from fontTools.varLib.instancer import instantiateVariableFont


    def make_base_table(ideo_coord: int):
        base = newTable("BASE")
        table = base.table = otTables.BASE()
        table.Version = 0x00010000
        table.VertAxis = None

        axis = table.HorizAxis = otTables.Axis()
        tags = axis.BaseTagList = otTables.BaseTagList()
        tags.BaselineTag = ["ideo", "romn"]
        tags.BaseTagCount = 2

        scripts = axis.BaseScriptList = otTables.BaseScriptList()
        scripts.BaseScriptRecord = []
        for tag in ("DFLT", "latn"):
            rec = otTables.BaseScriptRecord()
            rec.BaseScriptTag = tag
            bs = rec.BaseScript = otTables.BaseScript()
            bs.BaseLangSysRecord = []
            bs.BaseLangSysCount = 0
            bv = bs.BaseValues = otTables.BaseValues()
            bv.DefaultIndex = 1
            bv.BaseCoord = []
            for coord in (ideo_coord, 0):
                bc = otTables.BaseCoord()
                bc.Format = 1
                bc.Coordinate = coord
                bv.BaseCoord.append(bc)
            bv.BaseCoordCount = 2
            scripts.BaseScriptRecord.append(rec)
        scripts.BaseScriptCount = len(scripts.BaseScriptRecord)
        return base


    font = TTFont("GoogleSansFlex.ttf")

    # Preserve named instances (Medium/Bold/Italic) when pinning ROND=100
    for inst in font["fvar"].instances:
        if "ROND" in inst.coordinates:
            inst.coordinates["ROND"] = 100.0
    instantiateVariableFont(font, {"ROND": 100}, inplace=True)

    for rec in list(font["name"].names):
        text = rec.toUnicode()
        updated = text.replace("Google Sans Flex", "Google Sans Flex Rounded").replace(
            "GoogleSansFlex", "GoogleSansFlexRounded"
        )
        if updated != text:
            font["name"].setName(
                updated, rec.nameID, rec.platformID, rec.platEncID, rec.langID
            )

    # Add BASE table so Pango centers Latin digits inside Noto Sans CJK's kanji box
    upm = font["head"].unitsPerEm
    font["BASE"] = make_base_table(round(-180 * upm / 1000))

    font.save("GoogleSansFlexRounded.ttf")
  '';
in
stdenvNoCC.mkDerivation {
  pname = "google-sans";
  version = "0-unstable-2026-11-08";

  srcs = map (
    font:
    fetchurl {
      inherit (font) name url hash;
    }
  ) fonts;

  nativeBuildInputs = [ (python3.withPackages (ps: [ ps.fonttools ])) ];

  dontUnpack = true;

  buildPhase = ''
    runHook preBuild

    for src in $srcs; do
      cp "$src" "$(stripHash "$src")"
    done

    python3 ${builtins.toFile "make-rounded.py" makeRounded}

    runHook postBuild
  '';

  installPhase = ''
    runHook preInstall

    install -Dm444 -t "$out/share/fonts/truetype/google-sans" \
      GoogleSans.ttf \
      GoogleSans-Italic.ttf \
      GoogleSansFlex.ttf \
      GoogleSansFlexRounded.ttf

    runHook postInstall
  '';

  meta = {
    description = "Google Sans and Google Sans Flex font families";
    homepage = "https://fonts.google.com/specimen/Google+Sans";
    license = lib.licenses.ofl;
    platforms = lib.platforms.all;
  };
}
