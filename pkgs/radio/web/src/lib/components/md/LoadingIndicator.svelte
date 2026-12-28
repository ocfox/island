<script lang="ts" module>
  import {
    Easings,
    MaterialShapes,
    Morph,
    morphToPath,
    roundedPolygonToPath,
  } from "material-shapes-ts";

  const SEQUENCE = [
    MaterialShapes.SoftBurst,
    MaterialShapes.Cookie9Sided,
    MaterialShapes.Pentagon,
    MaterialShapes.Pill,
    MaterialShapes.Sunny,
    MaterialShapes.Cookie4Sided,
    MaterialShapes.Oval,
  ];

  const MORPHS = SEQUENCE.map(
    (shape, i) => new Morph(shape, SEQUENCE[(i + 1) % SEQUENCE.length]),
  );
  const DEFAULT_PATH = roundedPolygonToPath(SEQUENCE[0]).toSvgPathData();
  const STEP_MS = 650;
</script>

<script lang="ts">
  interface Props {
    size?: number;
    label?: string;
    contained?: boolean;
  }

  let { size = 48, label = "加载中", contained = false }: Props = $props();

  let pathD = $state(DEFAULT_PATH);
  let rotation = $state(0);

  $effect(() => {
    const mq = window.matchMedia("(prefers-reduced-motion: reduce)");
    let rafId = 0;
    let startTs = 0;

    const tick = (ts: number) => {
      if (!startTs) startTs = ts;
      const total = ts - startTs;
      const cyclePos = total / STEP_MS;
      const idx = Math.floor(cyclePos) % MORPHS.length;
      const rawT = cyclePos - Math.floor(cyclePos);
      const morphT = Easings.emphasized(Math.min(1, rawT / 0.78));
      pathD = morphToPath(MORPHS[idx], morphT).toSvgPathData();
      rotation = (cyclePos * 90 + morphT * 30) % 360;
      rafId = requestAnimationFrame(tick);
    };

    const sync = () => {
      if (rafId) {
        cancelAnimationFrame(rafId);
        rafId = 0;
      }
      if (mq.matches) {
        pathD = DEFAULT_PATH;
        rotation = 0;
        return;
      }
      startTs = 0;
      rafId = requestAnimationFrame(tick);
    };

    sync();
    mq.addEventListener("change", sync);
    return () => {
      mq.removeEventListener("change", sync);
      if (rafId) cancelAnimationFrame(rafId);
    };
  });

  const activeSize = $derived(Math.round(size * (38 / 48)));
</script>

<span
  role="status"
  aria-label={label}
  style:width="{size}px"
  style:height="{size}px"
  class="inline-grid shrink-0 place-items-center rounded-full {contained
    ? 'bg-[var(--md-primary-container)] text-[var(--md-on-primary-container)]'
    : 'text-[var(--md-primary)]'}"
>
  <svg
    viewBox="0 0 1 1"
    aria-hidden="true"
    style:width="{activeSize}px"
    style:height="{activeSize}px"
    style:transform="rotate({rotation.toFixed(1)}deg)"
    class="block overflow-visible"
  >
    <path d={pathD} fill="currentColor" />
  </svg>
</span>
