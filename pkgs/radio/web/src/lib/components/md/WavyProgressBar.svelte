<script lang="ts">
  import { untrack } from "svelte";

  interface Props {
    value: number;
    startMs?: number;
    endMs?: number;
    playing?: boolean;
    ariaLabel?: string;
    wavelength?: number;
    amplitude?: number;
    speed?: number;
    stopIndicator?: boolean;
  }

  let {
    value = 0,
    startMs,
    endMs,
    playing = false,
    ariaLabel = "播放进度",
    wavelength = 40,
    amplitude = 3,
    speed = 0.65,
    stopIndicator = false,
  }: Props = $props();

  const STROKE = 4;
  const HANDLE_W = 4;
  const HANDLE_H = 16;
  const GAP = 6 + STROKE / 2;
  const HEIGHT = 18;
  const MID_Y = HEIGHT / 2;

  let width = $state(0);
  let phase = $state(0);
  let curAmp = $state(0);
  let smoothPct = $state(untrack(() => Math.max(0, Math.min(100, value))));

  function rawTargetPct(): number {
    if (
      playing &&
      typeof startMs === "number" &&
      typeof endMs === "number" &&
      endMs > startMs
    ) {
      return Math.max(
        0,
        Math.min(100, ((Date.now() - startMs) / (endMs - startMs)) * 100),
      );
    }
    return Math.max(0, Math.min(100, value));
  }

  const displayPct = $derived(Math.max(0, Math.min(100, smoothPct)));

  $effect(() => {
    const hasClock =
      playing &&
      typeof startMs === "number" &&
      typeof endMs === "number" &&
      endMs > startMs;
    if (!hasClock) void value;

    const targetPct = rawTargetPct();
    const reduced =
      typeof window !== "undefined" &&
      window.matchMedia("(prefers-reduced-motion: reduce)").matches;

    if (reduced) {
      curAmp = 0;
      smoothPct = Math.max(0, Math.min(100, value));
      return;
    }

    const initialAmp = untrack(() => curAmp);
    const initialPct = untrack(() => smoothPct);
    if (!playing && initialAmp < 0.05 && Math.abs(targetPct - initialPct) < 0.05) {
      curAmp = 0;
      smoothPct = targetPct;
      return;
    }

    let raf = 0;
    let lastTs = 0;

    const tick = (ts: number) => {
      if (!lastTs) lastTs = ts;
      const dt = Math.min(0.05, (ts - lastTs) / 1000);
      lastTs = ts;

      const nextTarget = rawTargetPct();
      const diff = nextTarget - smoothPct;
      if (Math.abs(diff) > 1.5) {
        smoothPct += diff * Math.min(1, dt * 10);
      } else {
        smoothPct = nextTarget;
      }

      const activeWave = playing && smoothPct > 0 && smoothPct < 100;
      const desiredAmp = activeWave ? amplitude : 0;
      curAmp += (desiredAmp - curAmp) * Math.min(1, dt * 8);

      if (activeWave) {
        phase = (phase + dt * speed * Math.PI * 2) % (Math.PI * 2);
      }

      if (
        !activeWave &&
        Math.abs(desiredAmp - curAmp) < 0.05 &&
        Math.abs(nextTarget - smoothPct) < 0.05
      ) {
        curAmp = 0;
        smoothPct = nextTarget;
        raf = 0;
        return;
      }
      raf = requestAnimationFrame(tick);
    };

    raf = requestAnimationFrame(tick);
    return () => {
      if (raf) cancelAnimationFrame(raf);
    };
  });

  const geom = $derived.by(() => {
    const w = width;
    if (w <= 0) {
      return {
        handleX: 0,
        activePath: "",
        inactiveStart: 0,
        inactiveEnd: 0,
      };
    }

    const minX = HANDLE_W / 2;
    const maxX = Math.max(minX, w - HANDLE_W / 2);
    const handleX = minX + (displayPct / 100) * (maxX - minX);

    const activeStart = STROKE / 2;
    const activeEnd = handleX - HANDLE_W / 2 - GAP;
    let activePath = "";
    if (activeEnd > activeStart) {
      if (curAmp < 0.05) {
        activePath = `M ${activeStart.toFixed(2)} ${MID_Y} L ${activeEnd.toFixed(2)} ${MID_Y}`;
      } else {
        const step = 2;
        const freq = (Math.PI * 2) / wavelength;
        let d = "";
        for (let x = activeStart; x <= activeEnd; x += step) {
          const y = MID_Y + Math.sin(x * freq - phase) * curAmp;
          d += `${x === activeStart ? "M" : "L"} ${x.toFixed(2)} ${y.toFixed(2)} `;
        }
        const lastY = MID_Y + Math.sin(activeEnd * freq - phase) * curAmp;
        d += `L ${activeEnd.toFixed(2)} ${lastY.toFixed(2)}`;
        activePath = d;
      }
    }

    const inactiveStart = handleX + HANDLE_W / 2 + GAP;
    const inactiveEnd = w - STROKE / 2;

    return { handleX, activePath, inactiveStart, inactiveEnd };
  });
</script>

<div
  bind:clientWidth={width}
  role="progressbar"
  aria-label={ariaLabel}
  aria-valuenow={Math.round(displayPct)}
  aria-valuemin={0}
  aria-valuemax={100}
  style:height="{HEIGHT}px"
  class="relative w-full min-w-0 overflow-hidden select-none"
>
  {#if width > 0}
    <svg
      viewBox="0 0 {width} {HEIGHT}"
      aria-hidden="true"
      class="absolute inset-0 block h-full w-full"
    >
      {#if geom.inactiveEnd > geom.inactiveStart}
        <line
          x1={geom.inactiveStart}
          y1={MID_Y}
          x2={geom.inactiveEnd}
          y2={MID_Y}
          stroke="color-mix(in oklch, var(--md-on-surface) 20%, transparent)"
          stroke-width={STROKE}
          stroke-linecap="round"
        />
      {/if}

      {#if stopIndicator && displayPct < 98}
        <circle
          cx={width - STROKE / 2}
          cy={MID_Y}
          r={STROKE / 2}
          fill="var(--md-primary)"
        />
      {/if}

      {#if geom.activePath}
        <path
          d={geom.activePath}
          fill="none"
          stroke="var(--md-primary)"
          stroke-width={STROKE}
          stroke-linecap="round"
          stroke-linejoin="round"
        />
      {/if}

      <rect
        x={geom.handleX - HANDLE_W / 2}
        y={(HEIGHT - HANDLE_H) / 2}
        width={HANDLE_W}
        height={HANDLE_H}
        rx={HANDLE_W / 2}
        fill="var(--md-primary)"
      />
    </svg>
  {:else}
    <div class="absolute inset-0 flex items-center gap-[6px]" aria-hidden="true">
      {#if displayPct > 0}
        <span
          class="h-[4px] min-w-0 rounded-full bg-[var(--md-primary)]"
          style:flex-grow={displayPct}
        ></span>
      {/if}
      <span class="h-[16px] w-[4px] shrink-0 rounded-full bg-[var(--md-primary)]"></span>
      {#if displayPct < 100}
        <span
          class="h-[4px] min-w-0 rounded-full bg-[var(--md-surface-high)]"
          style:flex-grow={100 - displayPct}
        ></span>
      {/if}
    </div>
  {/if}
</div>
