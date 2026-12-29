<script lang="ts">
  import { tick, untrack } from "svelte";
  import { cubicOut } from "svelte/easing";
  import { fly } from "svelte/transition";
  import { Heart, RefreshCw, Search, Send, X } from "@lucide/svelte";
  import SegmentedControl from "$lib/components/md/SegmentedControl.svelte";
  import { elasticPress, ripple } from "$lib/actions";
  import { fadeThroughIn, fadeThroughOut } from "$lib/motion";
  import type { ChatMessage, QueueState, StationInfo, Track, User } from "$lib/types";

  export type SidebarTab = "chat" | "queue" | "library";
  type LibFilter = "all" | "likes";

  interface Props {
    tab: SidebarTab;
    hideTabs?: boolean;
    visible?: boolean;
    me: User;
    members: User[];
    messages: ChatMessage[];
    hasMoreMessages: boolean;
    queueState: QueueState;
    libTracks: Track[];
    libLoaded: boolean;
    libQuery: string;
    stations: StationInfo[];
    onTabChange: (tab: SidebarTab) => void;
    onSendChat: (body: string) => void;
    onLoadOlder: () => void;
    onSearchChange: (q: string) => void;
    onRefreshLibrary: () => void;
    onRequestTrack: (tr: Track) => void;
    onPlayTrack: (trackId: number) => void;
    onRemovePos: (pos: number) => void;
    onToggleLike: (trackId: number) => void;
  }

  let {
    tab,
    hideTabs = false,
    visible = true,
    me,
    members,
    messages,
    hasMoreMessages,
    queueState,
    libTracks,
    libLoaded,
    libQuery,
    stations,
    onTabChange,
    onSendChat,
    onLoadOlder,
    onSearchChange,
    onRefreshLibrary,
    onRequestTrack,
    onPlayTrack,
    onRemovePos,
    onToggleLike,
  }: Props = $props();

  const tabOptions: { value: SidebarTab; label: string }[] = [
    { value: "chat", label: "聊天" },
    { value: "queue", label: "队列" },
    { value: "library", label: "曲库" },
  ];

  const libFilterOptions: { value: LibFilter; label: string }[] = [
    { value: "all", label: "全部" },
    { value: "likes", label: "喜欢" },
  ];

  const tabOrder: SidebarTab[] = ["chat", "queue", "library"];
  let prevTab = untrack(() => tab);
  let tabDir = $state(0);

  $effect(() => {
    if (tab !== prevTab) {
      const from = tabOrder.indexOf(prevTab);
      const to = tabOrder.indexOf(tab);
      tabDir = to > from ? 1 : -1;
      prevTab = tab;
    }
  });

  let libFilter = $state<LibFilter>("all");
  let stationFilter = $state<string>("all");
  let chatInput = $state("");
  let chatBox = $state<HTMLDivElement | null>(null);
  let queueBox = $state<HTMLDivElement | null>(null);
  let nowPlayingEl = $state<HTMLDivElement | null>(null);
  let lastMsgId = 0;
  let lastChatTabOpen = false;
  let lastQueueTabOpen = false;
  let queueScrollAnchoredId = 0;
  // Seeded on the first non-empty batch (not mount time) so __BOOT__ mounting before ws hello
  // never animates or smooth-scrolls historical messages from top to bottom.
  let initialMaxMsgId = $state<number | null>(null);

  const activeStationBit = $derived(
    stationFilter === "all" ? 0 : (stations.find((s) => s.id === stationFilter)?.bit ?? 0),
  );

  const filteredTracks = $derived.by(() => {
    let base =
      libFilter === "likes"
        ? libTracks.filter((t) => (t.liked_by ?? []).includes(me.id))
        : libTracks;
    if (activeStationBit !== 0) {
      base = base.filter((t) => ((t.station_mask ?? 0) & activeStationBit) !== 0);
    }
    const q = libQuery.trim().toLowerCase();
    if (!q) return base;
    return base.filter((t) =>
      `${t.title} ${t.artist ?? ""} ${t.album ?? ""} ${t.file_name}`.toLowerCase().includes(q),
    );
  });

  $effect(() => {
    const inChat = visible && tab === "chat";
    const newest = messages.length > 0 ? messages[messages.length - 1].id : 0;
    const isFirstBatch = untrack(() => initialMaxMsgId === null) && newest > 0;
    if (isFirstBatch) {
      initialMaxMsgId = newest;
    }
    if (!inChat) {
      lastChatTabOpen = false;
      return;
    }
    const justOpened = !lastChatTabOpen;
    lastChatTabOpen = true;
    if (justOpened || newest !== lastMsgId) {
      lastMsgId = newest;
      const baseMax = untrack(() => initialMaxMsgId);
      const smooth = !justOpened && !isFirstBatch && baseMax !== null && newest > baseMax;
      void tick().then(() => {
        if (!chatBox) return;
        chatBox.scrollTo({
          top: chatBox.scrollHeight,
          behavior: smooth ? "smooth" : ("instant" as ScrollBehavior),
        });
      });
    }
  });

  // Always open the queue tab anchored at "正在播放" (history sits above for intentional scroll-up).
  $effect(() => {
    const inQueue = visible && tab === "queue";
    if (!inQueue) {
      lastQueueTabOpen = false;
      return;
    }
    const justOpened = !lastQueueTabOpen;
    lastQueueTabOpen = true;
    const curId = queueState.current?.id ?? 0;
    if (!curId) return;
    if (!justOpened && curId === queueScrollAnchoredId) return;
    queueScrollAnchoredId = curId;
    void tick().then(() => {
      if (!queueBox || !nowPlayingEl) return;
      queueBox.scrollTop = Math.max(0, nowPlayingEl.offsetTop - 8);
    });
  });

  function submitChat(e: SubmitEvent) {
    e.preventDefault();
    const body = chatInput.trim();
    if (!body) return;
    onSendChat(body);
    chatInput = "";
  }
</script>

<aside class="md-float-pane flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden rounded-[var(--md-shape-xl)] {hideTabs ? 'pt-3' : ''} lg:flex-none">
  {#if !hideTabs}
    <div class="shrink-0 p-3.5 pb-2.5">
      <SegmentedControl
        options={tabOptions}
        value={tab}
        onchange={onTabChange}
        fullWidth
        size="md"
        tone="secondary"
        ariaLabel="侧栏视图"
      />
    </div>
  {/if}

  <div class="md-crossfade-stack min-h-0 flex-1 overflow-hidden">
    {#if tab === "chat"}
      <section
        in:fadeThroughIn={{ dir: tabDir }}
        out:fadeThroughOut={{ dir: tabDir }}
        class="flex min-h-0 flex-col overflow-hidden"
      >
        {#if members.length > 0}
          <div class="flex shrink-0 flex-wrap items-center gap-1.5 px-4 pb-2.5">
            {#each members as m (m.id)}
              <span class="inline-flex items-center gap-1.5 rounded-full bg-[var(--md-surface)] py-0.5 pr-2.5 pl-0.5 text-[12px] text-[var(--md-on-surface-muted)]">
                <span class="grid h-[22px] w-[22px] place-items-center overflow-hidden rounded-full bg-[var(--md-primary-container)] text-[10.5px] font-bold text-[var(--md-on-primary-container)]">
                  {#if m.picture}
                    <img src={m.picture} alt="" class="h-full w-full object-cover" />
                  {:else}
                    {m.name.slice(0, 1).toUpperCase()}
                  {/if}
                </span>
                <span class="max-w-[96px] truncate">{m.name}</span>
              </span>
            {/each}
          </div>
        {/if}

        <div bind:this={chatBox} class="flex min-h-0 flex-1 flex-col overflow-y-auto px-3 pb-3">
          {#if hasMoreMessages}
            <button
              type="button"
              onclick={onLoadOlder}
              {@attach ripple}
              class="md-state md-focus mx-auto mb-3 flex h-[32px] shrink-0 cursor-pointer items-center rounded-full border-none bg-[var(--md-secondary-container)] px-3.5 text-[12px] font-bold text-[var(--md-on-secondary-container)]"
            >
              加载更早
            </button>
          {/if}
          <div class="mt-auto flex flex-col">
            {#each messages as m, i (m.id)}
              {const mine = $derived(m.user_id === me.id)}
              {const prev = $derived(i > 0 ? messages[i - 1] : null)}
              {const next = $derived(i + 1 < messages.length ? messages[i + 1] : null)}
              {const joinPrev = $derived(Boolean(prev && prev.kind === "chat" && prev.user_id === m.user_id))}
              {const joinNext = $derived(Boolean(next && next.kind === "chat" && next.user_id === m.user_id))}
              {const showName = $derived(!joinPrev)}
              {const isNew = $derived(initialMaxMsgId !== null && m.id > initialMaxMsgId)}
              {#if m.kind === "system"}
                <div
                  in:fly={isNew ? { y: 10, duration: 220, easing: cubicOut } : { duration: 0 }}
                  class="my-2 self-center rounded-full bg-[var(--md-surface)] px-3 py-1 text-[11.5px] text-[var(--md-on-surface-muted)]"
                >
                  {m.body}
                </div>
              {:else}
                <div
                  in:fly={isNew ? { y: 12, duration: 240, easing: cubicOut } : { duration: 0 }}
                  class="flex flex-col gap-0.5 {mine ? 'items-end' : 'items-start'} {i === 0 ? '' : showName ? 'mt-3' : 'mt-[2px]'}"
                >
                  {#if showName}
                    <span class="px-1 pb-0.5 text-[11.5px] font-bold text-[var(--md-on-surface-muted)]">
                      {m.user_name}
                    </span>
                  {/if}
                  <div
                    style:border-top-left-radius={mine ? "18px" : joinPrev ? "6px" : "18px"}
                    style:border-top-right-radius={mine ? (joinPrev ? "6px" : "18px") : "18px"}
                    style:border-bottom-right-radius={mine ? (joinNext ? "6px" : "18px") : "18px"}
                    style:border-bottom-left-radius={mine ? "18px" : joinNext ? "6px" : "18px"}
                    class="max-w-[90%] break-words px-3.5 py-2 text-[13.5px] leading-snug transition-[border-radius] duration-[var(--md-motion-spatial-fast-dur)] [transition-timing-function:var(--md-motion-spatial-fast)] {mine
                      ? 'bg-[var(--md-primary-container)]/85 text-[var(--md-on-primary-container)]'
                      : 'bg-[var(--md-surface-high)]/72 text-[var(--md-on-surface)]'}"
                  >
                    {m.body}
                  </div>
                </div>
              {/if}
            {/each}
          </div>
        </div>

        <form
          onsubmit={submitChat}
          class="shrink-0 px-3 pt-2 pb-[calc(12px+env(safe-area-inset-bottom,0px))]"
        >
          <div
            class="md-float-pill flex h-[52px] items-center gap-1.5 rounded-full py-1.5 pr-1.5 pl-4 transition-[box-shadow] duration-[var(--md-motion-effects-fast-dur)] focus-within:ring-2 focus-within:ring-[var(--md-secondary)]/70"
          >
            <input
              type="text"
              maxlength="2000"
              bind:value={chatInput}
              placeholder="发送消息…"
              autocomplete="off"
              class="min-w-0 flex-1 border-none bg-transparent text-[14px] text-[var(--md-on-surface)] outline-none placeholder:text-[var(--md-on-surface-muted)]/80"
            />
            <button
              type="submit"
              aria-label="发送"
              disabled={!chatInput.trim()}
              {@attach ripple}
              {@attach elasticPress}
              class="md-state md-focus-on-primary md-morph-btn grid h-[40px] w-[40px] shrink-0 cursor-pointer place-items-center border-none disabled:cursor-default {chatInput.trim()
                ? 'bg-[var(--md-primary)] text-[var(--md-on-primary)]'
                : 'bg-[var(--md-surface-highest)] text-[var(--md-on-surface-muted)]'}"
            >
              <Send class="h-4.5 w-4.5" />
            </button>
          </div>
        </form>
      </section>
    {:else if tab === "queue"}
      <section
        in:fadeThroughIn={{ dir: tabDir }}
        out:fadeThroughOut={{ dir: tabDir }}
        class="flex min-h-0 flex-col overflow-hidden"
      >
        <div bind:this={queueBox} class="relative min-h-0 flex-1 space-y-4 overflow-y-auto px-3 pb-4">
          {#if queueState.history.length > 0}
            <div class="space-y-1.5">
              <div class="px-2 text-[11.5px] font-bold text-[var(--md-on-surface-muted)]/75">
                历史
              </div>
              <div class="md-seg-list opacity-75">
                {#each queueState.history as tr, i (tr.id + '-h-' + i)}
                  <button
                    type="button"
                    onclick={() => onPlayTrack(tr.id)}
                    class="md-seg-item md-state flex w-full cursor-pointer flex-col gap-0.5 border-none bg-[var(--md-surface)] px-3 py-2 text-left"
                  >
                    <span class="truncate text-[13.5px] font-medium">{tr.title}</span>
                    <span class="truncate text-[11.5px] text-[var(--md-on-surface-muted)]">
                      {tr.artist || "—"}{tr.album ? ` · ${tr.album}` : ""}
                    </span>
                  </button>
                {/each}
              </div>
            </div>
          {/if}

          {#if queueState.current}
            <div bind:this={nowPlayingEl} class="space-y-1.5">
              <div class="px-2 text-[11.5px] font-bold text-[var(--md-primary)]">
                正在播放
              </div>
              <div class="rounded-[var(--md-shape-lg)] bg-[var(--md-secondary-container)] px-3 py-2.5 text-[var(--md-on-secondary-container)]">
                <div class="truncate text-[13.5px] font-bold">
                  {queueState.current.title}
                </div>
                <div class="truncate text-[11.5px] opacity-80">
                  {queueState.current.artist || "—"}{queueState.current.album ? ` · ${queueState.current.album}` : ""}
                </div>
              </div>
            </div>
          {/if}

          <div class="space-y-1.5">
            <div class="px-2 text-[11.5px] font-bold text-[var(--md-on-surface-muted)]">
              点歌
            </div>
            {#if queueState.requests.length === 0}
              <p class="px-2 py-2 text-[12.5px] text-[var(--md-on-surface-muted)]/75">
                接下来随机播放
              </p>
            {:else}
              <div class="md-seg-list">
                {#each queueState.requests as tr, i (tr.id + '-r-' + i)}
                  <div class="md-seg-item flex items-center gap-2 bg-[var(--md-surface)] px-3 py-2.5">
                    <button
                      type="button"
                      onclick={() => onPlayTrack(tr.id)}
                      class="flex min-w-0 flex-1 cursor-pointer flex-col gap-0.5 border-none bg-transparent p-0 text-left"
                    >
                      <span class="truncate text-[13.5px] font-medium">{tr.title}</span>
                      <span class="truncate text-[11.5px] text-[var(--md-on-surface-muted)]">
                        {tr.artist || "—"}{tr.album ? ` · ${tr.album}` : ""}
                      </span>
                    </button>
                    <button
                      type="button"
                      onclick={() => onRemovePos(i)}
                      aria-label="移出点歌"
                      class="md-state md-focus grid h-[30px] w-[30px] shrink-0 cursor-pointer place-items-center rounded-full border-none bg-transparent text-[var(--md-on-surface-muted)]"
                    >
                      <X class="h-3.5 w-3.5" />
                    </button>
                  </div>
                {/each}
              </div>
            {/if}
          </div>
        </div>
      </section>
    {:else}
      <section
        in:fadeThroughIn={{ dir: tabDir }}
        out:fadeThroughOut={{ dir: tabDir }}
        class="flex min-h-0 flex-col overflow-hidden"
      >
        <search class="flex shrink-0 items-center gap-1.5 px-3 pt-1 pb-2">
          <div
            class="flex h-[44px] min-w-0 flex-1 items-center gap-2 rounded-full bg-[var(--md-surface-high)] pr-1.5 pl-3.5 transition-[box-shadow] duration-[var(--md-motion-effects-fast-dur)] focus-within:ring-2 focus-within:ring-[var(--md-secondary)]/70"
          >
            <Search class="h-4 w-4 shrink-0 text-[var(--md-on-surface-muted)]" />
            <input
              type="search"
              value={libQuery}
              oninput={(e) => onSearchChange((e.currentTarget as HTMLInputElement).value)}
              onkeydown={(e) => {
                if (e.key === "Escape" && libQuery) {
                  e.preventDefault();
                  onSearchChange("");
                }
              }}
              aria-label="搜索曲库"
              placeholder={libFilter === "likes" ? "搜索喜欢的曲目…" : "搜索…"}
              class="min-w-0 flex-1 border-none bg-transparent text-[13.5px] text-[var(--md-on-surface)] outline-none placeholder:text-[var(--md-on-surface-muted)]/80"
            />
            {#if libQuery}
              <button
                type="button"
                onclick={() => onSearchChange("")}
                aria-label="清除搜索"
                class="md-state md-focus grid h-[30px] w-[30px] shrink-0 cursor-pointer place-items-center rounded-full border-none bg-transparent text-[var(--md-on-surface-muted)]"
              >
                <X class="h-3.5 w-3.5" />
              </button>
            {/if}
          </div>
          <button
            type="button"
            onclick={onRefreshLibrary}
            aria-label="刷新"
            title="刷新"
            {@attach ripple}
            class="md-state md-focus grid h-[40px] w-[40px] shrink-0 cursor-pointer place-items-center rounded-full border-none bg-transparent text-[var(--md-on-surface-muted)]"
          >
            <RefreshCw class="h-4 w-4" />
          </button>
        </search>
        <div class="shrink-0 px-3 pb-2">
          <SegmentedControl
            options={libFilterOptions}
            value={libFilter}
            onchange={(v) => (libFilter = v)}
            fullWidth
            size="sm"
            tone="secondary"
            ariaLabel="曲库筛选"
          />
        </div>
        {#if stations.length > 0}
          <div class="station-chips shrink-0 flex flex-wrap gap-1.5 px-3 pb-2.5" role="group" aria-label="风格筛选">
            {#each stations as st (st.id)}
              {const active = $derived(stationFilter === st.id)}
              <button
                type="button"
                onclick={() => (stationFilter = st.id)}
                aria-pressed={active}
                class="md-state md-focus shrink-0 cursor-pointer rounded-full border-none px-2.5 py-1 text-[11.5px] font-medium transition-colors {active
                  ? 'bg-[var(--md-primary-container)] text-[var(--md-on-primary-container)] font-semibold'
                  : 'bg-[var(--md-surface-high)]/75 text-[var(--md-on-surface-muted)]'}"
              >
                {st.label}
              </button>
            {/each}
          </div>
        {/if}
        <div class="min-h-0 flex-1 overflow-y-auto px-3 pb-3.5">
          {#if filteredTracks.length === 0}
            {#if libLoaded}
              <p class="mt-10 text-center text-[13px] text-[var(--md-on-surface-muted)]">
                {libFilter === "likes"
                  ? libQuery.trim()
                    ? "无匹配喜欢"
                    : "暂无喜欢"
                  : "暂无曲目"}
              </p>
            {/if}
          {:else}
            <div class="md-seg-list">
              {#each filteredTracks as tr (tr.id)}
                {const trLiked = $derived((tr.liked_by ?? []).includes(me.id))}
                {#if libFilter === "likes"}
                  <div class="md-seg-item flex items-center gap-2 bg-[var(--md-surface)] px-3 py-2.5">
                    <button
                      type="button"
                      onclick={() => onRequestTrack(tr)}
                      class="flex min-w-0 flex-1 cursor-pointer flex-col gap-0.5 border-none bg-transparent p-0 text-left"
                    >
                      <span class="truncate text-[13.5px] font-medium">{tr.title}</span>
                      <span class="truncate text-[11.5px] text-[var(--md-on-surface-muted)]">
                        {tr.artist || "—"}{tr.album ? ` · ${tr.album}` : ""}
                      </span>
                    </button>
                    <button
                      type="button"
                      onclick={() => onToggleLike(tr.id)}
                      aria-label="取消喜欢"
                      class="md-state md-focus grid h-[30px] w-[30px] shrink-0 cursor-pointer place-items-center rounded-full border-none bg-transparent text-[var(--md-primary)]"
                    >
                      <Heart class="h-3.5 w-3.5 fill-current" />
                    </button>
                  </div>
                {:else}
                  <button
                    type="button"
                    onclick={() => onRequestTrack(tr)}
                    class="md-seg-item md-state flex w-full cursor-pointer items-center gap-2 border-none bg-[var(--md-surface)] px-3 py-2.5 text-left"
                  >
                    <span class="flex min-w-0 flex-1 flex-col gap-0.5">
                      <span class="truncate text-[13.5px] font-medium">{tr.title}</span>
                      <span class="truncate text-[11.5px] text-[var(--md-on-surface-muted)]">
                        {tr.artist || "—"}{tr.album ? ` · ${tr.album}` : ""}
                      </span>
                    </span>
                    {#if trLiked}
                      <span class="grid h-[30px] w-[30px] shrink-0 place-items-center text-[var(--md-primary)]">
                        <Heart class="h-3.5 w-3.5 fill-current" />
                      </span>
                    {/if}
                  </button>
                {/if}
              {/each}
            </div>
          {/if}
        </div>
      </section>
    {/if}
  </div>
</aside>
