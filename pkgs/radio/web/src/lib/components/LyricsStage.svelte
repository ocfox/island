<script lang="ts">
  import { tick, untrack } from "svelte";
  import type { LyricLine } from "$lib/lrc";

  interface Props {
    lyrics: LyricLine[];
    loading?: boolean;
    elapsed: number;
  }

  let { lyrics = [], loading = false, elapsed = 0 }: Props = $props();

  let lyricsBox = $state<HTMLDivElement | null>(null);
  let activeIdx = $state(-1);
  let lastLyrics: LyricLine[] | null = null;

  // Scroll strictly inside lyricsBox (never calling scrollIntoView, which hijacks mobile page scroll).
  function scrollToLine(idx: number, behavior: ScrollBehavior = "smooth") {
    if (!lyricsBox) return;
    const el = lyricsBox.querySelectorAll<HTMLElement>("[data-lyric]")[idx];
    if (!el) return;
    const boxRect = lyricsBox.getBoundingClientRect();
    const elRect = el.getBoundingClientRect();
    const targetTop =
      lyricsBox.scrollTop +
      (elRect.top - boxRect.top) -
      (lyricsBox.clientHeight - elRect.height) / 2;
    lyricsBox.scrollTo({
      top: Math.max(0, targetTop),
      behavior,
    });
  }

  // Single effect: on track/lyrics swap, jump directly to the live line (never line 0 first),
  // eliminating the microtask bounce back to top on mid-track join or overlay unlock.
  $effect(() => {
    const list = lyrics;
    const pos = elapsed;
    let idx = -1;
    for (let i = 0; i < list.length; i++) {
      if (list[i].time <= pos) idx = i;
      else break;
    }
    const listChanged = list !== lastLyrics;
    if (listChanged) {
      lastLyrics = list;
      activeIdx = idx;
      if (list.length > 0) {
        const target = idx >= 0 ? idx : 0;
        void tick().then(() => {
          if (lastLyrics === list) scrollToLine(target, "instant" as ScrollBehavior);
        });
      }
      return;
    }
    const prevIdx = untrack(() => activeIdx);
    if (list.length > 0 && idx !== prevIdx) {
      activeIdx = idx;
      scrollToLine(idx >= 0 ? idx : 0, "smooth");
    }
  });

  // better-lyrics (@braccato/core) per-word animation state:
  // - swipe: soft mask sweep (-14% -> 114%) across solid highlight overlay
  // - glow: blooms quickly to 0.85rem then decays to 0 over max(1.2s, dur * 1.2)
  // - wobble: gentle scaleX/translateX nudge peaking at 12.5% and settling by 75%
  function wordAnim(lineIdx: number, wordIdx: number) {
    const line = lyrics[lineIdx];
    const words = line?.words;
    if (!words || !words[wordIdx]) {
      return { swipePct: -20, op: 0, glow: 0, wobble: 0, done: false };
    }
    const start = words[wordIdx].time;
    let end: number;
    if (wordIdx + 1 < words.length) {
      end = words[wordIdx + 1].time;
    } else if (lineIdx + 1 < lyrics.length) {
      end = Math.min(lyrics[lineIdx + 1].time, start + 1.8);
    } else {
      end = start + 1.2;
    }
    const dur = Math.max(0.14, Math.min(3.0, end - start));
    const el = elapsed - start;
    if (el <= 0) {
      return { swipePct: -20, op: 0, glow: 0, wobble: 0, done: false };
    }
    const p = Math.min(1, el / dur);
    const done = p >= 1;
    const swipePct = -14 + p * 128;

    const glowDur = Math.max(1.2, dur * 1.2);
    const gt = el / glowDur;
    let glow = 0;
    if (gt < 1) {
      glow = gt < 0.14 ? gt / 0.14 : Math.pow(1 - (gt - 0.14) / 0.86, 1.5);
    }

    const wt = el / 1.0;
    let wobble = 0;
    if (wt > 0 && wt < 0.75) {
      wobble = wt < 0.125 ? wt / 0.125 : Math.pow(1 - (wt - 0.125) / 0.625, 1.4);
    }

    return { swipePct, op: 1, glow, wobble, done };
  }
</script>

<section class="flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden">
  <div
    bind:this={lyricsBox}
    class="lyrics-mask lyrics-scroller flex min-h-0 flex-1 flex-col items-center gap-2.5 overflow-x-hidden overflow-y-auto px-4 text-center transition-opacity duration-300 sm:gap-5 sm:px-6 {loading ? 'opacity-0' : 'opacity-100'}"
  >
    {#if lyrics.length === 0}
      {#if !loading}
        <p class="my-auto text-center text-[15px] text-[var(--md-on-surface)]/50">
          暂无歌词
        </p>
      {/if}
    {:else}
      <div class="lyrics-pad" aria-hidden="true"></div>
      {#each lyrics as line, i (line.time + '-' + i)}
        <p
          data-lyric
          class="lyric-line m-0 max-w-[26ch] break-words text-center leading-tight {i === activeIdx
            ? 'scale-100 text-[20px] font-bold opacity-100 sm:text-[26px] lg:text-[28px] xl:text-[34px]'
            : 'scale-[0.96] text-[15px] font-medium text-[var(--md-on-surface)]/75 opacity-42 sm:text-[18px] lg:text-[20px] xl:text-[23px]'}"
        >
          {#if i === activeIdx && line.words}
            {#each line.words as w, wi (wi)}
              {const a = $derived(wordAnim(i, wi))}
              <span
                class="bl-word"
                style:--wob={a.wobble.toFixed(3)}
              >{w.text}<span
                  aria-hidden="true"
                  class="bl-word-hi {a.done ? 'is-done' : ''}"
                  style:--sw="{a.swipePct.toFixed(2)}%"
                  style:--hi-op={a.op}
                  style:--glow={a.glow.toFixed(3)}
                >{w.text}</span></span>
            {/each}
          {:else}
            <span class={i === activeIdx ? 'bl-line-active' : ''}>{line.text}</span>
          {/if}
        </p>
      {/each}
      <div class="lyrics-pad" aria-hidden="true"></div>
    {/if}
  </div>
</section>
