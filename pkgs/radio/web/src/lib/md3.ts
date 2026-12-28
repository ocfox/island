import {
  argbFromHex,
  type DynamicColor,
  Hct,
  hexFromArgb,
  MaterialDynamicColors,
  SchemeTonalSpot,
} from "@material/material-color-utilities";
import { MaterialShapes, roundedPolygonToPath } from "material-shapes-ts";

export const DEFAULT_SEED = "#d84365";

export function applySeedColor(seedHex: string): void {
  if (typeof document === "undefined") return;
  const safeSeed = /^#[0-9a-f]{6}$/i.test(seedHex) ? seedHex : DEFAULT_SEED;
  const sourceArgb = argbFromHex(safeSeed);
  const source = Hct.fromInt(sourceArgb);
  const scheme = new SchemeTonalSpot(source, true, 0.0, "2025");

  const hex = (role: DynamicColor): string => hexFromArgb(role.getArgb(scheme));
  const vars: Record<string, string> = {
    "--md-seed": safeSeed,
    "--md-primary": hex(MaterialDynamicColors.primary),
    "--md-on-primary": hex(MaterialDynamicColors.onPrimary),
    "--md-primary-container": hex(MaterialDynamicColors.primaryContainer),
    "--md-on-primary-container": hex(MaterialDynamicColors.onPrimaryContainer),
    "--md-secondary": hex(MaterialDynamicColors.secondary),
    "--md-on-secondary": hex(MaterialDynamicColors.onSecondary),
    "--md-secondary-container": hex(MaterialDynamicColors.secondaryContainer),
    "--md-on-secondary-container": hex(MaterialDynamicColors.onSecondaryContainer),
    "--md-tertiary": hex(MaterialDynamicColors.tertiary),
    "--md-on-tertiary": hex(MaterialDynamicColors.onTertiary),
    "--md-tertiary-container": hex(MaterialDynamicColors.tertiaryContainer),
    "--md-on-tertiary-container": hex(MaterialDynamicColors.onTertiaryContainer),
    "--md-canvas": hex(MaterialDynamicColors.surface),
    "--md-sidebar": hex(MaterialDynamicColors.surfaceContainerLow),
    "--md-surface": hex(MaterialDynamicColors.surfaceContainer),
    "--md-surface-low": hex(MaterialDynamicColors.surfaceContainerHigh),
    "--md-surface-high": hex(MaterialDynamicColors.surfaceContainerHighest),
    "--md-surface-highest": hex(MaterialDynamicColors.surfaceBright),
    "--md-on-surface": hex(MaterialDynamicColors.onSurface),
    "--md-on-surface-muted": hex(MaterialDynamicColors.onSurfaceVariant),
    "--md-on-surface-subtle": hex(MaterialDynamicColors.onSurfaceVariant),
    "--md-outline-variant": hex(MaterialDynamicColors.outlineVariant),
    "--md-outline": hex(MaterialDynamicColors.outline),
    "--md-inverse-surface": hex(MaterialDynamicColors.inverseSurface),
    "--md-inverse-on-surface": hex(MaterialDynamicColors.inverseOnSurface),
    "--md-danger": hex(MaterialDynamicColors.error),
  };

  const root = document.documentElement;
  for (const [k, v] of Object.entries(vars)) {
    root.style.setProperty(k, v);
  }
  root.style.setProperty("--ambient-color", safeSeed);
  root.style.setProperty("--ambient-canvas", vars["--md-canvas"]);
  const r = (sourceArgb >> 16) & 255;
  const g = (sourceArgb >> 8) & 255;
  const b = sourceArgb & 255;
  root.style.setProperty("--ambient-rgb", `${r}, ${g}, ${b}`);
}

/**
 * Generates a tiny pre-blurred data URL via progressive bilinear downsampling.
 * Avoids running expensive full-viewport CSS `filter: blur(72px)` on mobile GPUs,
 * which causes compositor tile flicker at the bottom edge during track crossfades.
 */
export function makeAmbientBlurUrl(img: HTMLImageElement): string | null {
  try {
    const size = 24;
    const mid = document.createElement("canvas");
    mid.width = 48;
    mid.height = 48;
    const mctx = mid.getContext("2d");
    if (!mctx) return null;
    mctx.imageSmoothingEnabled = true;
    mctx.imageSmoothingQuality = "high";
    mctx.drawImage(img, 0, 0, 48, 48);

    const tiny = document.createElement("canvas");
    tiny.width = 12;
    tiny.height = 12;
    const tctx = tiny.getContext("2d");
    if (!tctx) return null;
    tctx.imageSmoothingEnabled = true;
    tctx.imageSmoothingQuality = "high";
    tctx.drawImage(mid, 0, 0, 12, 12);

    const out = document.createElement("canvas");
    out.width = size;
    out.height = size;
    const octx = out.getContext("2d");
    if (!octx) return null;
    octx.imageSmoothingEnabled = true;
    octx.imageSmoothingQuality = "high";
    // Apply a subtle multi-pass box blur without relying on ctx.filter (older iOS Safari compatibility).
    octx.globalAlpha = 1;
    octx.drawImage(tiny, 0, 0, size, size);
    octx.globalAlpha = 0.45;
    for (const [dx, dy] of [
      [-1, 0],
      [1, 0],
      [0, -1],
      [0, 1],
    ]) {
      octx.drawImage(tiny, dx, dy, size, size);
    }
    return out.toDataURL("image/png");
  } catch {
    return null;
  }
}

export function extractSeedFromImage(img: HTMLImageElement): string {
  try {
    const c = document.createElement("canvas");
    c.width = 16;
    c.height = 16;
    const ctx = c.getContext("2d", { willReadFrequently: true });
    if (!ctx) return DEFAULT_SEED;
    ctx.drawImage(img, 0, 0, 16, 16);
    const data = ctx.getImageData(0, 0, 16, 16).data;
    let r = 0;
    let g = 0;
    let b = 0;
    let n = 0;
    for (let i = 0; i < data.length; i += 4) {
      const lum = 0.2126 * data[i] + 0.7152 * data[i + 1] + 0.0722 * data[i + 2];
      if (lum < 28 || lum > 225) continue;
      r += data[i];
      g += data[i + 1];
      b += data[i + 2];
      n++;
    }
    if (n === 0) return DEFAULT_SEED;
    const toHex = (v: number) =>
      Math.max(0, Math.min(255, Math.round(v / n)))
        .toString(16)
        .padStart(2, "0");
    return `#${toHex(r)}${toHex(g)}${toHex(b)}`;
  } catch {
    return DEFAULT_SEED;
  }
}

export const SHAPE_PATHS = {
  circle: roundedPolygonToPath(MaterialShapes.Circle).toSvgPathData(),
  clover4: roundedPolygonToPath(MaterialShapes.Clover4Leaf).toSvgPathData(),
  pentagon: roundedPolygonToPath(MaterialShapes.Pentagon).toSvgPathData(),
  cookie6: roundedPolygonToPath(MaterialShapes.Cookie6Sided).toSvgPathData(),
  cookie9: roundedPolygonToPath(MaterialShapes.Cookie9Sided).toSvgPathData(),
  flower: roundedPolygonToPath(MaterialShapes.Flower).toSvgPathData(),
  slanted: roundedPolygonToPath(MaterialShapes.Slanted).toSvgPathData(),
} as const;

export type ShapeName = keyof typeof SHAPE_PATHS;
