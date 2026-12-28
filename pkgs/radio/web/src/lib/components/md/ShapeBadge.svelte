<script lang="ts">
  import type { Snippet } from "svelte";
  import { SHAPE_PATHS, type ShapeName } from "$lib/md3";

  interface Props {
    shape: ShapeName;
    size?: number;
    class?: string;
    hoverRotate?: number;
    children?: Snippet;
  }

  let {
    shape,
    size = 32,
    class: className = "",
    hoverRotate = 0,
    children,
  }: Props = $props();

  const d = $derived(SHAPE_PATHS[shape]);
</script>

<span
  style:width="{size}px"
  style:height="{size}px"
  class="relative inline-grid shrink-0 place-items-center {className}"
>
  <svg
    viewBox="0 0 1 1"
    aria-hidden="true"
    style:--shape-rot="{hoverRotate}deg"
    class="pointer-events-none absolute inset-0 h-full w-full overflow-visible transition-transform duration-[var(--md-motion-spatial-fast-dur)] [transition-timing-function:var(--md-motion-spatial-fast)] group-hover:[transform:rotate(var(--shape-rot))_scale(1.08)]"
  >
    <path {d} fill="currentColor" />
  </svg>
  {#if children}
    <span class="relative z-10 grid place-items-center">
      {@render children()}
    </span>
  {/if}
</span>
