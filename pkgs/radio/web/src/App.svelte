<script lang="ts">
  import { onDestroy, onMount } from "svelte";
  import { cubicIn, cubicOut } from "svelte/easing";
  import { fade, scale } from "svelte/transition";
  import {
    AlertCircle,
    ChevronDown,
    Disc3,
    Heart,
    Library,
    ListMusic,
    MessageCircle,
    Music2,
    Play,
    Radio,
    Send,
    SkipBack,
    SkipForward,
    Users,
    Volume1,
    Volume2,
    VolumeX,
  } from "@lucide/svelte";
  import LoadingIndicator from "$lib/components/md/LoadingIndicator.svelte";
  import ShapeBadge from "$lib/components/md/ShapeBadge.svelte";
  import WavyProgressBar from "$lib/components/md/WavyProgressBar.svelte";
  import LyricsStage from "$lib/components/LyricsStage.svelte";
  import Sidebar, { type SidebarTab } from "$lib/components/Sidebar.svelte";
  import { elasticPress, ripple } from "$lib/actions";
  import { AudioEngine } from "$lib/audio.svelte";
  import { fmtTime, parseLRC, type LyricLine } from "$lib/lrc";
  import {
    applySeedColor,
    DEFAULT_SEED,
    extractSeedFromImage,
    makeAmbientBlurUrl,
  } from "$lib/md3";
  import type {
    ChatMessage,
    QueueState,
    RadioSnapshot,
    Track,
    User,
  } from "$lib/types";

  type CoverLayer = { id: number; url: string; ambientUrl: string | null; ready: boolean };
  type LyricsState =
    | { kind: "none" }
    | { kind: "loading" }
    | { kind: "ready"; lines: LyricLine[] };
  type StageClock = { startMs: number; endMs: number };
  type Stage = { track: Track; lyrics: LyricsState; clock: StageClock | null };

  let loading = $state(true);
  let wsReady = $state(false);
  let wsFallbackTimer: ReturnType<typeof setTimeout> | null = null;
  let me = $state<User | null>(null);
  let authError = $state<{ title: string; detail: string } | null>(null);

  let radio = $state<RadioSnapshot>({
    status: "stop",
    started_at_ms: 0,
    elapsed: 0,
    duration: 0,
    server_now_ms: 0,
    track: null,
  });
  let serverOffsetMs = 0;
  const rttSamples: { rtt: number; offset: number }[] = [];
  let displayElapsed = $state(0);

  let stage = $state<Stage | null>(null);
  let lastTrackId: number | null = null;
  const lyricsCache = new Map<number, { url: string; lines: LyricLine[]; done: boolean }>();
  const preloadedCovers = new Map<number, string>();
  let coverLayers = $state<CoverLayer[]>([]);
  let coverPruneTimer: ReturnType<typeof setTimeout> | null = null;
  let waitingForSwitch = $state(false);
  let waitingTimer: ReturnType<typeof setTimeout> | null = null;

  const currentTrack = $derived(stage?.track ?? null);
  const lyrics = $derived(stage?.lyrics.kind === "ready" ? stage.lyrics.lines : []);
  const lyricsLoading = $derived(stage?.lyrics.kind === "loading");
  const clockStartMs = $derived(stage?.clock?.startMs);
  const clockEndMs = $derived(stage?.clock?.endMs);

  type MobileTab = "play" | SidebarTab;
  const mobileTabOrder: MobileTab[] = ["play", "chat", "queue", "library"];
  let isDesktop = $state(
    typeof window !== "undefined" ? window.matchMedia("(min-width: 1024px)").matches : true,
  );
  let mobileTab = $state<MobileTab>("play");
  const mobileTabIdx = $derived(Math.max(0, mobileTabOrder.indexOf(mobileTab)));
  let tab = $state<SidebarTab>("chat");
  let members = $state<User[]>([]);
  let messages = $state<ChatMessage[]>([]);
  let hasMoreMessages = $state(false);
  let libTracks = $state<Track[]>([]);
  let libLoaded = $state(false);
  let libLoading = false;
  let libQuery = $state("");
  let lastMissingLibSig = "";

  const libMap = $derived(new Map(libTracks.map((t) => [t.id, t])));
  const queueState = $derived<QueueState>({
    history: (radio.history_ids ?? [])
      .map((id) => libMap.get(id))
      .filter((t): t is Track => Boolean(t)),
    current: radio.track ?? null,
    requests: (radio.request_ids ?? [])
      .map((id) => libMap.get(id))
      .filter((t): t is Track => Boolean(t)),
  });

  let snack = $state<string | null>(null);
  let snackTimer: ReturnType<typeof setTimeout> | null = null;
  let stationMenuOpen = $state(false);
  let stationMenuEl = $state<HTMLDivElement | null>(null);

  const activeStationInfo = $derived.by(() => {
    const list = radio.stations ?? [];
    const cur = radio.station ?? "all";
    return list.find((s) => s.id === cur) ?? { id: "all", label: "全部", bit: 0, count: libTracks.length };
  });

  let ws: WebSocket | null = null;
  let wsRetryTimer: ReturnType<typeof setTimeout> | null = null;
  let wsAttempts = 0;
  let pingTimer: ReturnType<typeof setInterval> | null = null;
  let rafId = 0;
  let lastSyncCheck = 0;

  const audio = new AudioEngine({
    getRadio: () => radio,
    getServerOffsetMs: () => serverOffsetMs,
    onError: (msg) => {
      clearWaiting();
      showSnack(msg);
    },
    onTrackCommitted: (tr) => {
      if (lastTrackId === tr.id && stage?.track.id !== tr.id) {
        commitTrack(tr);
      } else {
        clearWaiting();
      }
    },
  });

  const isPlaying = $derived(radio.status === "play");
  const bufferingRaw = $derived(
    radio.status === "loading" ||
      Boolean(radio.loading_next) ||
      audio.bufferingNext ||
      waitingForSwitch,
  );
  let showBuffering = $state(false);
  let bufferingTimer: ReturnType<typeof setTimeout> | null = null;
  $effect(() => {
    if (bufferingRaw) {
      if (!bufferingTimer && !showBuffering) {
        bufferingTimer = setTimeout(() => {
          bufferingTimer = null;
          showBuffering = true;
        }, 1000);
      }
    } else {
      if (bufferingTimer) {
        clearTimeout(bufferingTimer);
        bufferingTimer = null;
      }
      showBuffering = false;
    }
  });
  let initialCoverGateDone = $state(false);
  let initialCoverTimer: ReturnType<typeof setTimeout> | null = null;
  const activeDuration = $derived(
    radio.track?.id === currentTrack?.id && radio.duration > 0
      ? radio.duration
      : (currentTrack?.duration ?? 0),
  );
  const likedByList = $derived(currentTrack?.liked_by ?? []);
  const isLiked = $derived(Boolean(me && likedByList.includes(me.id)));
  const likeCount = $derived(likedByList.length);
  const progressPct = $derived(
    activeDuration > 0
      ? Math.max(0, Math.min(100, (displayElapsed / activeDuration) * 100))
      : 0,
  );
  const hasReadyCover = $derived(coverLayers.some((l) => l.ready));
  const initialOverlayLoading = $derived(
    wsReady && !initialCoverGateDone && coverLayers.length > 0 && !hasReadyCover,
  );
  $effect(() => {
    if (!wsReady || initialCoverGateDone) return;
    if (hasReadyCover || coverLayers.length === 0) {
      initialCoverGateDone = true;
      if (initialCoverTimer) {
        clearTimeout(initialCoverTimer);
        initialCoverTimer = null;
      }
      return;
    }
    if (!initialCoverTimer) {
      initialCoverTimer = setTimeout(() => {
        initialCoverTimer = null;
        initialCoverGateDone = true;
      }, 1200);
    }
  });

  function showSnack(msg: string) {
    snack = msg;
    if (snackTimer) clearTimeout(snackTimer);
    snackTimer = setTimeout(() => {
      snack = null;
    }, 2400);
  }

  function clearWaiting() {
    waitingForSwitch = false;
    if (waitingTimer) {
      clearTimeout(waitingTimer);
      waitingTimer = null;
    }
  }

  function startWaiting() {
    waitingForSwitch = true;
    if (waitingTimer) clearTimeout(waitingTimer);
    waitingTimer = setTimeout(() => {
      waitingForSwitch = false;
      waitingTimer = null;
    }, 5000);
  }

  function pushCoverLayer(id: number, url: string | undefined) {
    if (coverPruneTimer) {
      clearTimeout(coverPruneTimer);
      coverPruneTimer = null;
    }
    if (!url) {
      coverLayers = [];
      applySeedColor(DEFAULT_SEED);
      return;
    }
    const top = coverLayers[coverLayers.length - 1];
    if (top && top.id === id && top.url === url) return;
    const base = top && top.ready ? [top] : coverLayers.slice(-1);
    coverLayers = [...base, { id, url, ambientUrl: null, ready: false }];
  }

  function markCoverLayerReady(id: number, img: HTMLImageElement) {
    const seed = extractSeedFromImage(img);
    const ambientUrl = makeAmbientBlurUrl(img);
    // Attach the pre-blurred ambient texture while ready is still false (opacity: 0),
    // then flip ready=true on the next frame so both cover and ambient smoothly fade 0 -> 1.
    if (ambientUrl) {
      coverLayers = coverLayers.map((l) => (l.id === id ? { ...l, ambientUrl } : l));
    }
    requestAnimationFrame(() => {
      requestAnimationFrame(() => {
        const idx = coverLayers.findIndex((l) => l.id === id);
        if (idx === -1) return;
        const isTop = idx === coverLayers.length - 1;
        coverLayers = coverLayers.map((l, i) => (i === idx ? { ...l, ready: true } : l));
        if (isTop) {
          applySeedColor(seed);
          if (coverPruneTimer) clearTimeout(coverPruneTimer);
          coverPruneTimer = setTimeout(() => {
            if (coverLayers.length > 1) {
              coverLayers = coverLayers.slice(-1);
            }
            coverPruneTimer = null;
          }, 1400);
        }
      });
    });
  }

  function markCoverLayerError(id: number) {
    const idx = coverLayers.findIndex((l) => l.id === id);
    if (idx === -1) return;
    const isTop = idx === coverLayers.length - 1;
    coverLayers = coverLayers.filter((l) => l.id !== id);
    if (isTop) applySeedColor(DEFAULT_SEED);
  }

  function preloadTrackAssets(tr: Track | null | undefined) {
    if (!tr) return;
    if (tr.cover_url && preloadedCovers.get(tr.id) !== tr.cover_url) {
      preloadedCovers.delete(tr.id);
      preloadedCovers.set(tr.id, tr.cover_url);
      while (preloadedCovers.size > 4) {
        const oldestKey = preloadedCovers.keys().next().value;
        if (oldestKey === undefined || oldestKey === tr.id) break;
        preloadedCovers.delete(oldestKey);
      }
      const img = new Image();
      img.src = tr.cover_url;
    }
    if (!tr.lyrics_url) {
      lyricsCache.set(tr.id, { url: "", lines: [], done: true });
      return;
    }
    const existing = lyricsCache.get(tr.id);
    if (existing && existing.url === tr.lyrics_url) return;
    const url = tr.lyrics_url;
    const entry = { url, lines: [] as LyricLine[], done: false };
    lyricsCache.set(tr.id, entry);
    // Keep at most 4 cached entries (current, transitioning, next, spare).
    while (lyricsCache.size > 4) {
      const oldestKey = lyricsCache.keys().next().value;
      if (oldestKey === undefined || oldestKey === tr.id) break;
      lyricsCache.delete(oldestKey);
    }
    void (async () => {
      try {
        const resp = await fetch(url, { credentials: "same-origin" });
        if (resp.ok) entry.lines = parseLRC(await resp.text());
      } catch {
        /* ignore */
      } finally {
        entry.done = true;
        // If commitTrack already ran before the lyrics fetch finished, apply them now.
        if (stage?.track.id === tr.id && lyricsCache.get(tr.id) === entry) {
          stage = {
            ...stage,
            lyrics: entry.lines.length > 0 ? { kind: "ready", lines: entry.lines } : { kind: "none" },
          };
        }
      }
    })();
  }

  function clockFromSnap(snap: RadioSnapshot): StageClock | null {
    if (snap.status !== "play" || snap.duration <= 0 || snap.started_at_ms <= 0) return null;
    const startMs = snap.started_at_ms - serverOffsetMs;
    return { startMs, endMs: startMs + snap.duration * 1000 };
  }

  function commitTrack(tr: Track) {
    clearWaiting();
    const cached = lyricsCache.get(tr.id);
    const hasCached = Boolean(cached && cached.url === (tr.lyrics_url ?? ""));
    const initialLyrics: LyricsState = !tr.lyrics_url
      ? { kind: "none" }
      : hasCached && cached!.done
        ? cached!.lines.length > 0
          ? { kind: "ready", lines: cached!.lines }
          : { kind: "none" }
        : { kind: "loading" };
    const clock = radio.track?.id === tr.id ? clockFromSnap(radio) : null;
    stage = { track: tr, lyrics: initialLyrics, clock };
    pushCoverLayer(tr.id, tr.cover_url);
    if (!hasCached && tr.lyrics_url) {
      void loadLyrics(tr.id, tr.lyrics_url);
    }
    if (clock) displayElapsed = audio.serverTargetElapsed();
    updateMediaSession(tr);
  }

  async function loadLyrics(trackId: number, url: string) {
    try {
      const resp = await fetch(url, { credentials: "same-origin" });
      if (!resp.ok) {
        if (stage?.track.id === trackId) stage = { ...stage, lyrics: { kind: "none" } };
        return;
      }
      const lines = parseLRC(await resp.text());
      if (stage?.track.id === trackId) {
        stage = {
          ...stage,
          lyrics: lines.length > 0 ? { kind: "ready", lines } : { kind: "none" },
        };
      }
    } catch {
      if (stage?.track.id === trackId) stage = { ...stage, lyrics: { kind: "none" } };
    }
  }

  function updateMediaSession(tr: Track) {
    if (!("mediaSession" in navigator)) return;
    navigator.mediaSession.metadata = new MediaMetadata({
      title: tr.title,
      artist: tr.artist ?? "",
      album: tr.album ?? "伊布电台",
      artwork: tr.cover_url
        ? [{ src: new URL(tr.cover_url, location.origin).href }]
        : [],
    });
    try {
      navigator.mediaSession.setActionHandler("play", () => audio.setTuned(true));
      navigator.mediaSession.setActionHandler("pause", () => audio.pauseForExternal());
      navigator.mediaSession.setActionHandler("nexttrack", () => sendPlayer("next"));
      navigator.mediaSession.setActionHandler("previoustrack", () => sendPlayer("prev"));
    } catch {
      /* ignore */
    }
  }

  function applyRadio(snap: RadioSnapshot) {
    const prevStartedAtMs = radio.started_at_ms;
    radio = snap;
    const tr = snap.track ?? null;
    if (!tr) {
      displayElapsed = 0;
      lyricsCache.clear();
      preloadedCovers.clear();
      audio.reset();
      if (lastTrackId !== null) {
        lastTrackId = null;
        stage = null;
        coverLayers = [];
        applySeedColor(DEFAULT_SEED);
      }
      return;
    }

    if (lastTrackId === null || tr.id !== lastTrackId) {
      const hadTrack = lastTrackId !== null;
      const keepCurrentVisuals =
        hadTrack &&
        snap.status !== "stop" &&
        stage !== null &&
        audio.isAudiblyPlaying();
      lastTrackId = tr.id;
      if (keepCurrentVisuals) {
        preloadTrackAssets(tr);
        audio.sync(true);
      } else {
        displayElapsed = audio.serverTargetElapsed();
        commitTrack(tr);
        audio.sync(hadTrack);
      }
    } else {
      if (waitingForSwitch && snap.started_at_ms !== prevStartedAtMs) {
        clearWaiting();
      }
      if (stage?.track.id === tr.id) {
        const nextClock = clockFromSnap(snap);
        const shouldFetchLyrics =
          Boolean(tr.lyrics_url) && stage.lyrics.kind === "none";
        stage = {
          ...stage,
          clock: nextClock,
          lyrics: shouldFetchLyrics ? { kind: "loading" } : stage.lyrics,
        };
        if (shouldFetchLyrics && tr.lyrics_url) {
          void loadLyrics(tr.id, tr.lyrics_url);
        }
      }
      audio.sync(false);
      const histIds = snap.history_ids ?? [];
      const prevTrack = histIds.length > 0 ? (libMap.get(histIds[histIds.length - 1]) ?? null) : null;
      if (snap.next_track) preloadTrackAssets(snap.next_track);
      if (prevTrack) preloadTrackAssets(prevTrack);
      if (audio.tuned) audio.preloadNext(snap.next_track, displayElapsed, activeDuration, prevTrack);
    }
  }

  function wsSend(payload: Record<string, unknown>) {
    if (ws && ws.readyState === WebSocket.OPEN) {
      ws.send(JSON.stringify(payload));
    }
  }

  function sendPlayer(action: string, extra: Record<string, unknown> = {}) {
    if (action === "prev") {
      const forcePrev = displayElapsed <= 3 && (radio.history_ids?.length ?? 0) > 0;
      if (forcePrev) startWaiting();
      wsSend({ type: "player", action, force_prev: forcePrev, ...extra });
      return;
    }
    if (action === "next" || action === "play_track") {
      startWaiting();
    }
    wsSend({ type: "player", action, ...extra });
  }

  function requestTrack(tr: Track) {
    sendPlayer("request", { track_id: tr.id });
    showSnack(`已加入点歌：${tr.title}`);
  }

  function connectWS() {
    if (wsRetryTimer) clearTimeout(wsRetryTimer);
    if (ws && (ws.readyState === WebSocket.OPEN || ws.readyState === WebSocket.CONNECTING)) {
      return;
    }
    const proto = location.protocol === "https:" ? "wss:" : "ws:";
    const sock = new WebSocket(`${proto}//${location.host}/ws`);
    ws = sock;

    sock.addEventListener("open", () => {
      wsAttempts = 0;
      wsSend({ type: "ping", t0: Date.now() });
      if (pingTimer) clearInterval(pingTimer);
      pingTimer = setInterval(() => wsSend({ type: "ping", t0: Date.now() }), 20000);
    });

    sock.addEventListener("message", async (ev) => {
      let msg: Record<string, unknown>;
      try {
        msg = JSON.parse(String(ev.data));
      } catch {
        return;
      }
      if (msg.type === "pong" && typeof msg.t0 === "number" && typeof msg.server_now_ms === "number") {
        const rtt = Math.max(0, Date.now() - msg.t0);
        const sampleOffset = msg.server_now_ms - (msg.t0 + rtt / 2);
        // Classic NTP min-RTT filter: pick the lowest-RTT sample from the last 8 probes
        // so transient TCP retransmission spikes never pull the playback clock off.
        rttSamples.push({ rtt, offset: sampleOffset });
        if (rttSamples.length > 8) rttSamples.shift();
        let best = rttSamples[0];
        for (const s of rttSamples) {
          if (s.rtt < best.rtt) best = s;
        }
        serverOffsetMs = best.offset;
        const cur = audio.activeDeck();
        if (stage && radio.track?.id === stage.track.id && radio.status === "play" && (!audio.tuned || !cur || cur.paused)) {
          stage = { ...stage, clock: clockFromSnap(radio) };
        }
        return;
      }
      if (msg.type === "hello") {
        if (wsFallbackTimer) {
          clearTimeout(wsFallbackTimer);
          wsFallbackTimer = null;
        }
        if (typeof msg.server_now_ms === "number") {
          serverOffsetMs = msg.server_now_ms - Date.now();
        }
        if (msg.me) me = msg.me as User;
        if (msg.radio) applyRadio(msg.radio as RadioSnapshot);
        members = (msg.members as User[]) ?? [];
        const initMsgs = (msg.messages as ChatMessage[]) ?? [];
        messages = initMsgs;
        hasMoreMessages = initMsgs.length >= 80;
        if (!libLoaded && !libLoading) void loadLibrary();
        wsReady = true;
        loading = false;
      } else if (msg.type === "radio" && msg.radio) {
        applyRadio(msg.radio as RadioSnapshot);
        // Self-heal library if a newly uploaded track appears in queue IDs before manual refresh.
        if (libLoaded) {
          const allIds = [
            ...((msg.radio as RadioSnapshot).history_ids ?? []),
            ...((msg.radio as RadioSnapshot).request_ids ?? []),
          ];
          const missing = allIds.filter((id) => !libMap.has(id));
          if (missing.length > 0) {
            const sig = missing.join(",");
            if (sig !== lastMissingLibSig) {
              lastMissingLibSig = sig;
              void loadLibrary();
            }
          } else {
            lastMissingLibSig = "";
          }
        }
      } else if (msg.type === "track_deleted" && typeof msg.track_id === "number") {
        const delId = msg.track_id;
        lyricsCache.delete(delId);
        libTracks = libTracks.filter((t) => t.id !== delId);
      } else if (msg.type === "likes" && typeof msg.track_id === "number") {
        const likedBy = (msg.liked_by as string[]) ?? [];
        if (stage?.track.id === msg.track_id) {
          stage = { ...stage, track: { ...stage.track, liked_by: likedBy } };
        }
        if (radio.track?.id === msg.track_id) {
          radio = { ...radio, track: { ...radio.track, liked_by: likedBy } };
        }
        libTracks = libTracks.map((t) =>
          t.id === msg.track_id ? { ...t, liked_by: likedBy } : t,
        );
      } else if (msg.type === "presence") {
        members = (msg.members as User[]) ?? [];
      } else if (msg.type === "message" && msg.message) {
        messages = [...messages, msg.message as ChatMessage];
      }
    });

    sock.addEventListener("close", () => {
      ws = null;
      const delay = Math.min(15000, 1500 * Math.pow(1.6, wsAttempts++));
      wsRetryTimer = setTimeout(connectWS, delay);
    });
  }

  async function loadOlderMessages() {
    if (messages.length === 0) return;
    const resp = await fetch(`/api/messages?before=${messages[0].id}`, {
      credentials: "same-origin",
    });
    if (!resp.ok) return;
    const data = await resp.json();
    const older = (data.messages as ChatMessage[]) ?? [];
    hasMoreMessages = older.length >= 80;
    if (older.length > 0) messages = [...older, ...messages];
  }

  async function loadLibrary() {
    if (libLoading) return;
    libLoading = true;
    try {
      const resp = await fetch("/api/library", { credentials: "same-origin" });
      if (!resp.ok) return;
      const data = await resp.json();
      libTracks = (data.tracks as Track[]) ?? [];
      libLoaded = true;
    } catch {
      /* ignore */
    } finally {
      libLoading = false;
    }
  }

  function handleTabChange(next: SidebarTab) {
    tab = next;
    if (next === "library" && !libLoaded) void loadLibrary();
  }

  function handleMobileTab(next: MobileTab) {
    mobileTab = next;
    if (next !== "play") handleTabChange(next);
  }

  function handleUnlockClick() {
    audio.unbindAutoUnlock();
    audio.unlockDecks();
    audio.setTuned(true);
  }

  onMount(() => {
    const mq = window.matchMedia("(min-width: 1024px)");
    const onMq = (e: MediaQueryListEvent) => {
      isDesktop = e.matches;
    };
    isDesktop = mq.matches;
    mq.addEventListener("change", onMq);

    const params = new URLSearchParams(location.search);
    const errTitle = params.get("auth_error");
    if (errTitle) {
      authError = { title: errTitle, detail: params.get("detail") ?? "" };
      history.replaceState({}, "", "/");
    }

    const w = window as unknown as {
      __BOOT__?: { me: User; radio: RadioSnapshot } | null;
    };
    if ("__BOOT__" in w) {
      const boot = w.__BOOT__;
      if (boot && boot.me) {
        me = boot.me;
        if (boot.radio?.server_now_ms) {
          serverOffsetMs = boot.radio.server_now_ms - Date.now();
        }
        if (boot.radio) applyRadio(boot.radio);
        wsReady = true;
        loading = false;
        connectWS();
        void loadLibrary();
      } else {
        loading = false;
      }
    } else {
      void (async () => {
        try {
          const resp = await fetch("/api/me", { credentials: "same-origin" });
          if (resp.ok) {
            const data = await resp.json();
            me = data.user as User;
            connectWS();
            void loadLibrary();
            wsFallbackTimer = setTimeout(() => {
              wsReady = true;
              loading = false;
            }, 4500);
          } else {
            loading = false;
          }
        } catch {
          loading = false;
        }
      })();
    }

    const tickFrame = (ts: number) => {
      const cur = audio.activeDeck();
      const playingThis = Boolean(
        audio.tuned &&
          cur &&
          !cur.paused &&
          audio.activeTrackId === stage?.track.id &&
          Number.isFinite(cur.currentTime),
      );
      if (playingThis && cur && stage) {
        displayElapsed = audio.currentElapsed();
        const effectiveDuration =
          activeDuration > 0
            ? activeDuration
            : Number.isFinite(cur.duration) && cur.duration > 0
              ? cur.duration
              : 0;
        if (effectiveDuration > 0) {
          const expectedStart = Date.now() - displayElapsed * 1000;
          const durMs = effectiveDuration * 1000;
          const prev = stage.clock;
          if (
            !prev ||
            Math.abs(expectedStart - prev.startMs) > 250 ||
            Math.abs(prev.endMs - prev.startMs - durMs) > 250
          ) {
            stage = {
              ...stage,
              clock: { startMs: expectedStart, endMs: expectedStart + durMs },
            };
          }
        }
      } else {
        displayElapsed = audio.serverTargetElapsed();
      }
      // Run sync & preload checks regardless of paused/mismatch state so transient AbortErrors self-heal.
      if (ts - lastSyncCheck > 500) {
        lastSyncCheck = ts;
        if (audio.tuned && radio.status === "play") {
          audio.sync(false);
        }
        audio.tickPreload(displayElapsed, activeDuration);
      }
      rafId = requestAnimationFrame(tickFrame);
    };
    rafId = requestAnimationFrame(tickFrame);

    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape" && stationMenuOpen) stationMenuOpen = false;
    };
    const onPointerDown = (e: PointerEvent) => {
      if (stationMenuOpen && stationMenuEl && !stationMenuEl.contains(e.target as Node)) {
        stationMenuOpen = false;
      }
    };
    window.addEventListener("keydown", onKeyDown);
    window.addEventListener("pointerdown", onPointerDown);
    return () => {
      mq.removeEventListener("change", onMq);
      window.removeEventListener("keydown", onKeyDown);
      window.removeEventListener("pointerdown", onPointerDown);
    };
  });

  onDestroy(() => {
    clearWaiting();
    if (bufferingTimer) clearTimeout(bufferingTimer);
    if (initialCoverTimer) clearTimeout(initialCoverTimer);
    if (coverPruneTimer) clearTimeout(coverPruneTimer);
    if (wsFallbackTimer) clearTimeout(wsFallbackTimer);
    if (pingTimer) clearInterval(pingTimer);
    if (wsRetryTimer) clearTimeout(wsRetryTimer);
    if (snackTimer) clearTimeout(snackTimer);
    if (rafId) cancelAnimationFrame(rafId);
    audio.destroy();
    ws?.close();
  });
</script>

<audio
  bind:this={audio.deckA}
  onpause={(e) => audio.handleDeckPause(e.currentTarget as HTMLAudioElement)}
  preload="auto"
  playsinline
></audio>
<audio
  bind:this={audio.deckB}
  onpause={(e) => audio.handleDeckPause(e.currentTarget as HTMLAudioElement)}
  preload="auto"
  playsinline
></audio>

{#if loading || (me && !wsReady)}
  <main class="flex min-h-dvh flex-col items-center justify-center gap-3.5 bg-[var(--md-canvas)]">
    <LoadingIndicator size={52} />
    <span class="text-[13px] font-medium tracking-wide text-[var(--md-on-surface-muted)]">
      {me ? "正在同步电台…" : "正在加载…"}
    </span>
  </main>
{:else if !me}
  <main
    class="grid min-h-dvh place-items-center p-6"
    style:background="radial-gradient(ellipse 65% 50% at 50% 0%, rgba(var(--ambient-rgb), 0.18), transparent 72%), var(--md-canvas)"
  >
    <section
      class="flex w-full max-w-[360px] flex-col items-center gap-4 rounded-[var(--md-shape-xl)] bg-[var(--md-surface)] px-7 py-9 text-center shadow-[var(--md-modal-shadow)]"
    >
      <ShapeBadge shape="cookie9" size={76} class="text-[var(--md-primary-container)]">
        {#if authError}
          <AlertCircle class="h-8 w-8 text-[var(--md-on-primary-container)]" />
        {:else}
          <Radio class="h-8 w-8 text-[var(--md-on-primary-container)]" />
        {/if}
      </ShapeBadge>

      <h1 class="m-0 text-[28px] font-bold tracking-tight">
        {authError ? authError.title : "伊布电台"}
      </h1>
      {#if authError?.detail}
        <p class="m-0 mb-2 text-[14px] text-[var(--md-on-surface-muted)]">
          {authError.detail}
        </p>
      {/if}

      <a
        href="/auth/login"
        {@attach ripple}
        {@attach elasticPress}
        class="md-state md-focus-on-primary inline-flex h-[48px] w-full items-center justify-center gap-2 rounded-full bg-[var(--md-primary)] px-6 text-[14.5px] font-bold text-[var(--md-on-primary)] no-underline"
      >
        <Send class="h-4 w-4" />
        <span>Telegram 登录</span>
      </a>
    </section>
  </main>
{:else}
  <!-- Ambient pre-blurred album cover backdrop (pure GPU opacity crossfade, zero mobile blur tile flicker) -->
  <div class="ambient-backdrop pointer-events-none fixed inset-0 z-0 overflow-hidden" aria-hidden="true">
    <div class="ambient-blur-group">
      {#each coverLayers as layer (layer.id)}
        {#if layer.ambientUrl}
          <img
            src={layer.ambientUrl}
            alt=""
            class="ambient-layer-img absolute inset-0 h-full w-full object-cover transition-opacity duration-[900ms] ease-out {layer.ready ? 'opacity-100' : 'opacity-0'}"
          />
        {/if}
      {/each}
    </div>
    <div class="ambient-glow absolute inset-0"></div>
    <div class="ambient-scrim absolute inset-0"></div>
  </div>

  {#snippet headerBar()}
    <header class="flex h-[44px] shrink-0 items-center justify-between px-1">
      <div class="flex min-w-0 items-center gap-2">
        <span class="font-display shrink-0 text-[20px] tracking-tight drop-shadow-[0_2px_10px_rgba(0,0,0,0.35)]">
          伊布电台
        </span>
        {#if (radio.stations?.length ?? 0) > 0}
          <div bind:this={stationMenuEl} class="relative">
            <button
              type="button"
              onclick={() => {
                stationMenuOpen = !stationMenuOpen;
              }}
              aria-haspopup="listbox"
              aria-expanded={stationMenuOpen}
              aria-label="切换电台频道"
              class="md-state md-focus md-float-pill inline-flex h-[28px] cursor-pointer items-center gap-1 rounded-full border-none px-2.5 text-[11.5px] font-semibold text-[var(--md-on-surface)]/88 transition-colors"
            >
              <span class="max-w-[78px] truncate">{activeStationInfo.label}</span>
              <ChevronDown
                class="h-3 w-3 shrink-0 opacity-75 transition-transform duration-200 {stationMenuOpen ? 'rotate-180' : ''}"
              />
            </button>
            {#if stationMenuOpen}
              <div
                role="listbox"
                aria-label="电台频道"
                in:scale={{ start: 0.94, duration: 160, easing: cubicOut }}
                out:fade={{ duration: 120, easing: cubicIn }}
                class="md-float-pill absolute top-[34px] left-0 z-50 min-w-[164px] origin-top-left rounded-[18px] bg-[var(--md-surface)]/92 p-1.5 shadow-[var(--md-modal-shadow)] backdrop-blur-xl"
              >
                {#each radio.stations ?? [] as st (st.id)}
                  {const active = $derived((radio.station ?? "all") === st.id)}
                  <button
                    type="button"
                    role="option"
                    aria-selected={active}
                    onclick={() => {
                      stationMenuOpen = false;
                      sendPlayer("set_station", { station: st.id });
                      showSnack(st.id === "all" ? "已调台至全部曲目" : `已调台至「${st.label}」`);
                    }}
                    class="md-state md-focus tabular flex w-full cursor-pointer items-center justify-between gap-3 rounded-[12px] border-none px-2.5 py-1.5 text-left text-[12.5px] transition-colors {active
                      ? 'bg-[var(--md-secondary-container)] font-bold text-[var(--md-on-secondary-container)]'
                      : 'bg-transparent font-medium text-[var(--md-on-surface)]/88'}"
                  >
                    <span>{st.label}</span>
                    <span class="text-[11px] opacity-65">{st.count}</span>
                  </button>
                {/each}
              </div>
            {/if}
          </div>
        {/if}
      </div>

      <div class="flex items-center gap-1.5">
        {#if isDesktop}
          <!-- Desktop expandable floating volume pill (speaker stays pinned right; slider expands left) -->
          <div class="vol-pill md-float-pill inline-flex h-[32px] flex-row-reverse items-center rounded-full">
            <button
              type="button"
              onclick={(e) => {
                audio.toggleMute();
                (e.currentTarget as HTMLButtonElement).blur();
              }}
              aria-label={audio.muted || audio.volume === 0 ? "取消静音" : "静音"}
              title={audio.muted || audio.volume === 0 ? "取消静音" : `音量 ${audio.volPct}%`}
              class="md-focus grid h-[32px] w-[32px] shrink-0 cursor-pointer place-items-center rounded-full border-none bg-transparent text-[var(--md-on-surface)]/85"
            >
              {#if audio.muted || audio.volume === 0}
                <VolumeX class="h-3.5 w-3.5" />
              {:else if audio.volume < 0.5}
                <Volume1 class="h-3.5 w-3.5" />
              {:else}
                <Volume2 class="h-3.5 w-3.5" />
              {/if}
            </button>
            <div class="vol-pill-wrap flex items-center">
              <input
                type="range"
                min="0"
                max="1"
                step="0.01"
                value={audio.muted ? 0 : audio.volume}
                oninput={(e) => audio.setVolume(Number((e.currentTarget as HTMLInputElement).value))}
                onpointerup={(e) => (e.currentTarget as HTMLInputElement).blur()}
                aria-label="音量"
                style:--vol-pct="{audio.volPct}%"
                class="vol-slider"
              />
            </div>
          </div>
        {/if}

        <span
          class="md-float-pill tabular inline-flex h-[32px] items-center gap-1.5 rounded-full px-3 text-[12.5px] font-medium text-[var(--md-on-surface)]/85"
          title="在线听众"
        >
          <Users class="h-3.5 w-3.5" />
          <span>{members.length}</span>
        </span>
      </div>
    </header>
  {/snippet}

  {#snippet coverArt()}
    <div class="relative mx-auto aspect-square w-[clamp(136px,22dvh,210px)] max-w-[58vw] shrink-0 rounded-[18px] lg:w-full lg:max-w-[320px] lg:rounded-[24px] {hasReadyCover ? 'md-cover-shadow' : ''}">
      <div
        class="absolute inset-0 grid place-items-center transition-opacity duration-500 ease-out {hasReadyCover ? 'pointer-events-none opacity-0' : 'opacity-100'}"
        aria-hidden={hasReadyCover}
      >
        <ShapeBadge
          shape="flower"
          size={120}
          class="text-[var(--md-surface-low)]/80 lg:scale-165"
        >
          <Music2 class="h-10 w-10 text-[var(--md-primary)]/75" />
        </ShapeBadge>
      </div>
      {#each coverLayers as layer (layer.id)}
        <img
          src={layer.url}
          alt={layer.id === currentTrack?.id ? (currentTrack?.title ?? "") : ""}
          onload={(e) => markCoverLayerReady(layer.id, e.currentTarget as HTMLImageElement)}
          onerror={() => markCoverLayerError(layer.id)}
          class="absolute inset-0 h-full w-full rounded-[18px] object-cover transition-[opacity,transform] duration-[520ms] ease-out lg:rounded-[24px] {layer.ready ? 'scale-100 opacity-100' : 'scale-[1.02] opacity-0'}"
        />
      {/each}
    </div>
  {/snippet}

  {#snippet trackMeta()}
    <div class="md-crossfade-stack w-full max-w-[320px]">
      {#key currentTrack?.id ?? 0}
        <div
          in:fade={{ duration: 320, easing: cubicOut }}
          out:fade={{ duration: 200, easing: cubicIn }}
          class="flex w-full flex-col gap-0.5 text-center lg:gap-1"
        >
          <h1 class="font-display m-0 line-clamp-1 text-[18px] leading-snug tracking-tight break-words drop-shadow-[0_2px_12px_rgba(0,0,0,0.35)] lg:line-clamp-2 lg:text-[24px]">
            {currentTrack?.title ?? "—"}
          </h1>
          {#if currentTrack?.artist}
            <p class="m-0 truncate text-[13px] font-medium text-[var(--md-on-surface)]/80 lg:text-[15px]">
              {currentTrack.artist}
            </p>
          {/if}
          {#if isDesktop && currentTrack?.album}
            <p class="m-0 truncate text-[12.5px] text-[var(--md-on-surface-muted)]/85">
              {currentTrack.album}
            </p>
          {/if}
        </div>
      {/key}
    </div>
  {/snippet}

  {#snippet progressBar()}
    <div class="flex w-full max-w-[320px] flex-col gap-1.5">
      <div class="transition-opacity duration-300 {showBuffering ? 'animate-pulse opacity-65' : 'opacity-100'}">
        <WavyProgressBar
          value={progressPct}
          startMs={clockStartMs}
          endMs={clockEndMs}
          playing={isPlaying}
          ariaLabel={currentTrack ? `${currentTrack.title} 播放进度` : "播放进度"}
        />
      </div>
      <div class="tabular flex items-center justify-between text-[12px] font-medium text-[var(--md-on-surface)]/70">
        <span>{currentTrack ? fmtTime(displayElapsed) : "-:--"}</span>
        {#if showBuffering}
          <span class="inline-flex items-center gap-1.5 text-[11px] text-[var(--md-primary)]/85">
            <span class="h-1.5 w-1.5 animate-pulse rounded-full bg-[var(--md-primary)]"></span>
            缓冲中
          </span>
        {/if}
        <span>{currentTrack && activeDuration > 0 ? fmtTime(activeDuration) : "-:--"}</span>
      </div>
    </div>
  {/snippet}

  {#snippet transportControls()}
    <div class="flex items-center justify-center gap-2.5">
      <div class="inline-flex items-center gap-[2px]" role="group" aria-label="切歌">
        <button
          type="button"
          onclick={() => sendPlayer("prev")}
          aria-label="上一首"
          title="上一首"
          {@attach ripple}
          {@attach elasticPress}
          style:--seg-r-tl="20px"
          style:--seg-r-bl="20px"
          style:--seg-r-tr="8px"
          style:--seg-r-br="8px"
          class="md-state md-focus md-connected-item md-float-pill grid h-[42px] w-[58px] cursor-pointer place-items-center border-none text-[var(--md-on-surface)]"
        >
          <SkipBack class="h-4.5 w-4.5" />
        </button>
        <button
          type="button"
          onclick={() => sendPlayer("next")}
          aria-label="下一首"
          title="下一首"
          {@attach ripple}
          {@attach elasticPress}
          style:--seg-r-tl="8px"
          style:--seg-r-bl="8px"
          style:--seg-r-tr="20px"
          style:--seg-r-br="20px"
          class="md-state md-focus md-connected-item md-float-pill grid h-[42px] w-[58px] cursor-pointer place-items-center border-none text-[var(--md-on-surface)]"
        >
          <SkipForward class="h-4.5 w-4.5" />
        </button>
      </div>

      {#if currentTrack}
        <button
          type="button"
          onclick={() => sendPlayer("toggle_like", { track_id: currentTrack.id })}
          aria-label={isLiked ? "取消喜欢" : "喜欢"}
          aria-pressed={isLiked}
          title={isLiked ? "取消喜欢" : "喜欢"}
          {@attach ripple}
          {@attach elasticPress}
          class="md-state md-focus md-morph-btn md-float-pill tabular inline-flex h-[42px] min-w-[46px] cursor-pointer items-center justify-center gap-1.5 border-none px-3.5 text-[13px] font-bold text-[var(--md-on-surface)]/85"
        >
          <Heart
            class="h-4 w-4 transition-colors duration-[var(--md-motion-effects-fast-dur)] {isLiked
              ? 'fill-current text-[var(--md-primary)]'
              : ''}"
          />
          {#if likeCount > 0}
            <span>{likeCount}</span>
          {/if}
        </button>
      {/if}
    </div>
  {/snippet}

  {#snippet sidebarPane(hideTabs: boolean, currentUser: User, visible = true)}
    <Sidebar
      {tab}
      {hideTabs}
      {visible}
      me={currentUser}
      {members}
      {messages}
      {hasMoreMessages}
      {queueState}
      {libTracks}
      {libLoaded}
      {libQuery}
      stations={radio.stations ?? []}
      onTabChange={handleTabChange}
      onSendChat={(body) => wsSend({ type: "chat", body })}
      onLoadOlder={() => void loadOlderMessages()}
      onSearchChange={(q) => {
        libQuery = q;
      }}
      onRefreshLibrary={() => void loadLibrary()}
      onRequestTrack={requestTrack}
      onPlayTrack={(track_id) => sendPlayer("play_track", { track_id })}
      onRemovePos={(pos) => sendPlayer("remove_pos", { pos })}
      onToggleLike={(track_id) => sendPlayer("toggle_like", { track_id })}
    />
  {/snippet}

  {#if isDesktop}
    <div
      in:fade={{ duration: 280, easing: cubicOut }}
      class="relative z-10 grid h-dvh grid-cols-[340px_minmax(0,1fr)_340px] gap-4 overflow-hidden p-4 xl:grid-cols-[380px_minmax(0,1fr)_364px] xl:gap-6 xl:p-6"
    >
      <!-- Column 1: Floating Now Playing Deck -->
      <div class="flex min-h-0 min-w-0 flex-col gap-3.5">
        {@render headerBar()}
        <section class="flex min-h-0 flex-1 flex-col items-center justify-center gap-6 px-3 py-4">
          {@render coverArt()}
          <div class="flex w-full max-w-[320px] min-w-0 flex-col items-center gap-5">
            {@render trackMeta()}
            {@render progressBar()}
            {@render transportControls()}
          </div>
        </section>
      </div>

      <!-- Column 2: Open Floating Lyrics Stage -->
      <LyricsStage {lyrics} loading={lyricsLoading} elapsed={displayElapsed} />

      <!-- Column 3: Floating M3E Supporting Pane -->
      {@render sidebarPane(false, me)}
    </div>
  {:else}
    <div
      in:fade={{ duration: 280, easing: cubicOut }}
      class="relative z-10 flex h-dvh flex-col overflow-hidden px-3 pt-3 pb-0"
    >
      <div class="md-crossfade-stack min-h-0 flex-1 overflow-hidden">
        <!-- Play view stays mounted for smooth crossfades and zero re-mount jitter -->
        <div
          inert={mobileTab !== "play"}
          class="mobile-pane-layer flex min-h-0 flex-col gap-2 {mobileTab === 'play'
            ? 'opacity-100'
            : 'is-hidden scale-[0.985]'}"
        >
          {@render headerBar()}
          <div class="flex shrink-0 flex-col items-center gap-2.5 px-2 pt-1">
            {@render coverArt()}
            {@render trackMeta()}
          </div>
          <LyricsStage {lyrics} loading={lyricsLoading} elapsed={displayElapsed} />
          <div class="flex shrink-0 flex-col items-center gap-2.5 px-3 pt-2 pb-1">
            {@render progressBar()}
            {@render transportControls()}
          </div>
        </div>

        <!-- Sidebar stays mounted on mobile so chat/queue/library preserve scroll & filter state -->
        <div
          inert={mobileTab === "play"}
          class="mobile-pane-layer flex min-h-0 flex-col overflow-hidden {mobileTab !== 'play'
            ? 'opacity-100'
            : 'is-hidden scale-[0.985]'}"
        >
          {@render sidebarPane(true, me, mobileTab !== "play")}
        </div>
      </div>

      <!-- Floating M3E Mobile Dock with sliding pill indicator -->
      <nav
        aria-label="主导航"
        class="shrink-0 pt-2.5 pb-[calc(12px+env(safe-area-inset-bottom,0px))]"
      >
        <div class="md-float-pill relative grid h-[60px] grid-cols-4 items-center rounded-full p-1.5">
          <div
            class="dock-indicator"
            style:transform="translateX({mobileTabIdx * 100}%)"
            aria-hidden="true"
          ></div>
          {#each [
            { id: "play" as const, label: "播放", icon: Disc3 },
            { id: "chat" as const, label: "聊天", icon: MessageCircle },
            { id: "queue" as const, label: "队列", icon: ListMusic },
            { id: "library" as const, label: "曲库", icon: Library },
          ] as item (item.id)}
            {const active = $derived(mobileTab === item.id)}
            {const Icon = $derived(item.icon)}
            <button
              type="button"
              onclick={() => handleMobileTab(item.id)}
              aria-current={active ? "page" : undefined}
              {@attach ripple}
              {@attach elasticPress}
              class="md-state md-focus relative z-10 flex h-full min-w-0 cursor-pointer flex-col items-center justify-center gap-0.5 rounded-full border-none bg-transparent px-1 transition-colors duration-[var(--md-motion-effects-fast-dur)] {active
                ? 'text-[var(--md-on-secondary-container)]'
                : 'text-[var(--md-on-surface-muted)]'}"
            >
              <Icon class="h-[19px] w-[19px]" />
              <span class="text-[11px] font-bold leading-none">{item.label}</span>
            </button>
          {/each}
        </div>
      </nav>
    </div>
  {/if}

  {#if (audio.needsGesture && isPlaying) || initialOverlayLoading}
    <div
      role="dialog"
      aria-modal="true"
      aria-label={initialOverlayLoading ? "正在准备电台" : "点击任意地方播放"}
      tabindex="-1"
      onclick={() => {
        if (!initialOverlayLoading) handleUnlockClick();
      }}
      onkeydown={(e) => {
        if (!initialOverlayLoading && (e.key === "Enter" || e.key === " ")) {
          e.preventDefault();
          handleUnlockClick();
        }
      }}
      in:fade={{ duration: 220, easing: cubicOut }}
      out:fade={{ duration: 200, easing: cubicIn }}
      class="fixed inset-0 z-50 grid place-items-center bg-[var(--md-scrim)]/42 p-6 {initialOverlayLoading ? 'cursor-wait' : 'cursor-pointer'}"
    >
      <div
        in:scale={{ start: 0.92, duration: 300, easing: cubicOut }}
        out:scale={{ start: 0.96, duration: 180, easing: cubicIn }}
        class="md-float-pill flex flex-col items-center gap-4 rounded-[var(--md-shape-xl)] bg-[var(--md-surface)]/85 px-9 py-7 text-center shadow-[var(--md-modal-shadow)]"
      >
        {#if initialOverlayLoading}
          <LoadingIndicator size={52} />
          <h2 class="m-0 text-[16px] font-bold tracking-tight text-[var(--md-on-surface)]">
            正在同步电台…
          </h2>
        {:else}
          <ShapeBadge shape="cookie9" size={60} class="text-[var(--md-primary-container)]">
            <Play class="h-6.5 w-6.5 translate-x-[1.5px] fill-current text-[var(--md-on-primary-container)]" />
          </ShapeBadge>
          <h2 class="m-0 text-[18px] font-bold tracking-tight text-[var(--md-on-surface)]">
            点击任意地方播放
          </h2>
        {/if}
      </div>
    </div>
  {/if}

  {#if snack}
    <div
      role="status"
      class="fixed bottom-[calc(88px+env(safe-area-inset-bottom,0px))] left-1/2 z-50 -translate-x-1/2 rounded-[var(--md-shape-md)] bg-[var(--md-inverse-surface)] px-4.5 py-3 text-[13px] font-bold text-[var(--md-inverse-on-surface)] shadow-[var(--md-modal-shadow)] lg:bottom-[calc(20px+env(safe-area-inset-bottom,0px))]"
    >
      {snack}
    </div>
  {/if}
{/if}
