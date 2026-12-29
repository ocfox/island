<script lang="ts" generics="T extends string">
  import type { Snippet } from "svelte";
  import { elasticPress, ripple } from "$lib/actions";

  interface Option {
    value: T;
    label: string;
    icon?: Snippet;
  }

  interface Props {
    options: Option[];
    value: T;
    onchange: (next: T) => void;
    size?: "sm" | "md" | "lg";
    elastic?: boolean;
    fullWidth?: boolean;
    tone?: "primary" | "secondary";
    ariaLabel?: string;
  }

  let {
    options,
    value,
    onchange,
    size = "md",
    elastic = true,
    fullWidth = false,
    tone = "secondary",
    ariaLabel,
  }: Props = $props();

  let groupEl: HTMLDivElement | undefined = $state();

  function onKeydown(e: KeyboardEvent, idx: number) {
    if (options.length === 0) return;
    let nextIdx: number | null = null;
    if (e.key === "ArrowRight" || e.key === "ArrowDown") {
      nextIdx = (idx + 1) % options.length;
    } else if (e.key === "ArrowLeft" || e.key === "ArrowUp") {
      nextIdx = (idx - 1 + options.length) % options.length;
    } else if (e.key === "Home") {
      nextIdx = 0;
    } else if (e.key === "End") {
      nextIdx = options.length - 1;
    }
    if (nextIdx === null) return;
    e.preventDefault();
    const nextOpt = options[nextIdx];
    onchange(nextOpt.value);
    groupEl?.querySelectorAll<HTMLButtonElement>('[role="radio"]')[nextIdx]?.focus();
  }
</script>

<div
  bind:this={groupEl}
  role="radiogroup"
  aria-label={ariaLabel}
  class="items-center gap-[2px] {fullWidth ? 'flex w-full' : 'inline-flex'}"
>
  {#each options as opt, idx (opt.value)}
    {const active = $derived(opt.value === value)}
    {const isFirst = $derived(idx === 0)}
    {const isLast = $derived(idx === options.length - 1)}
    {const pillR = $derived(size === "sm" ? "16px" : size === "lg" ? "24px" : "20px")}
    {const startR = $derived(active || isFirst ? pillR : "8px")}
    {const endR = $derived(active || isLast ? pillR : "8px")}
    <button
      type="button"
      role="radio"
      aria-checked={active}
      tabindex={active ? 0 : -1}
      onclick={() => onchange(opt.value)}
      onkeydown={(e) => onKeydown(e, idx)}
      {@attach ripple}
      {@attach elastic ? elasticPress : undefined}
      style:--seg-r-tl={startR}
      style:--seg-r-bl={startR}
      style:--seg-r-tr={endR}
      style:--seg-r-br={endR}
      class="md-state md-connected-item inline-flex cursor-pointer items-center justify-center gap-1.5 border-none text-center font-semibold whitespace-nowrap {size === 'sm'
        ? 'h-[34px] px-3 text-[12.5px]'
        : size === 'lg'
          ? 'h-[48px] px-5 text-[14.5px]'
          : 'h-[40px] px-4 text-[13.5px]'} {fullWidth ? 'min-w-0 flex-1' : 'min-w-[56px]'} {active
        ? tone === 'secondary'
          ? 'md-focus z-10 bg-[var(--md-secondary-container)] text-[var(--md-on-secondary-container)]'
          : 'md-focus-on-primary z-10 bg-[var(--md-primary)] text-[var(--md-on-primary)]'
        : 'md-focus bg-[var(--md-surface)] text-[var(--md-on-surface-muted)] hover:text-[var(--md-on-surface)]'}"
    >
      {#if opt.icon}
        {@render opt.icon()}
      {/if}
      <span class="leading-none">{opt.label}</span>
    </button>
  {/each}
</div>
