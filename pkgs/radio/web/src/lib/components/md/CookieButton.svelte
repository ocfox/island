<script lang="ts" module>
  import {
    Easings,
    MaterialShapes,
    Morph,
    morphToPath,
    roundedPolygonToPath,
  } from "material-shapes-ts";

  const ACTIVE_PATH = roundedPolygonToPath(
    MaterialShapes.Cookie9Sided,
  ).toSvgPathData();
  const IDLE_PATH = roundedPolygonToPath(MaterialShapes.Circle).toSvgPathData();
  const TO_ACTIVE = new Morph(
    MaterialShapes.Circle,
    MaterialShapes.Cookie9Sided,
  );
  const TO_IDLE = new Morph(MaterialShapes.Cookie9Sided, MaterialShapes.Circle);
</script>

<script lang="ts">
  import type { Snippet } from "svelte";
  import { untrack } from "svelte";
  import { elasticPress, ripple } from "$lib/actions";

  interface Props {
    active?: boolean;
    onclick?: () => void;
    title?: string;
    sizeClass?: string;
    children: Snippet;
  }

  let {
    active = false,
    onclick,
    title,
    sizeClass = "h-[68px] w-[68px] sm:h-[76px] sm:w-[76px]",
    children,
  }: Props = $props();

  let pathD = $state(untrack(() => (active ? ACTIVE_PATH : IDLE_PATH)));
  let prevActive: boolean | undefined;

  $effect(() => {
    const target = active;
    if (prevActive === undefined) {
      prevActive = target;
      pathD = target ? ACTIVE_PATH : IDLE_PATH;
      return;
    }
    if (prevActive === target) return;
    prevActive = target;

    if (window.matchMedia("(prefers-reduced-motion: reduce)").matches) {
      pathD = target ? ACTIVE_PATH : IDLE_PATH;
      return;
    }

    const morph = target ? TO_ACTIVE : TO_IDLE;
    const duration = 500;
    let rafId = 0;
    let startTs = 0;

    const tick = (ts: number) => {
      if (!startTs) startTs = ts;
      const t = Math.min(1, (ts - startTs) / duration);
      pathD = morphToPath(morph, Easings.emphasized(t)).toSvgPathData();
      if (t < 1) {
        rafId = requestAnimationFrame(tick);
      } else {
        pathD = target ? ACTIVE_PATH : IDLE_PATH;
      }
    };

    rafId = requestAnimationFrame(tick);
    return () => {
      if (rafId) cancelAnimationFrame(rafId);
    };
  });
</script>

<button
  type="button"
  {onclick}
  {title}
  aria-label={title}
  {@attach ripple}
  {@attach elasticPress}
  class="md-focus-on-primary group relative grid shrink-0 cursor-pointer place-items-center rounded-full border-none bg-transparent {sizeClass}"
>
  <span
    aria-hidden="true"
    class="pointer-events-none absolute inset-0 transition-transform duration-[var(--md-motion-spatial-fast-dur)] [transition-timing-function:var(--md-motion-spatial-fast)] group-hover:scale-[1.07]"
  >
    <svg
      viewBox="0 0 1 1"
      class="block h-full w-full overflow-visible transition-transform duration-[var(--md-motion-spatial-default-dur)] [transition-timing-function:var(--md-motion-spatial-default)]"
      style:transform={active ? "rotate(28deg)" : "rotate(0deg) scale(0.94)"}
      style:filter="drop-shadow(0 6px 14px color-mix(in oklch, var(--md-primary) 28%, transparent))"
    >
      <path d={pathD} fill="var(--md-primary)" />
    </svg>
  </span>
  <span class="relative z-10 grid place-items-center text-[var(--md-on-primary)]">
    {@render children()}
  </span>
</button>
