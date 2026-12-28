<script lang="ts">
  import { onDestroy, onMount, tick } from "svelte";
  import { cubicIn, cubicOut } from "svelte/easing";
  import { fade, scale } from "svelte/transition";
  import {
    AlertCircle,
    Heart,
    Music2,
    Play,
    Radio,
    RefreshCw,
    Search,
    Send,
    SkipBack,
    SkipForward,
    Users,
    Volume1,
    Volume2,
    VolumeX,
    X,
  } from "@lucide/svelte";
  import LoadingIndicator from "$lib/components/md/LoadingIndicator.svelte";
  import SegmentedControl from "$lib/components/md/SegmentedControl.svelte";
  import ShapeBadge from "$lib/components/md/ShapeBadge.svelte";
  import WavyProgressBar from "$lib/components/md/WavyProgressBar.svelte";
  import { elasticPress, ripple } from "$lib/actions";
  import { fmtTime, parseLRC, type LyricLine } from "$lib/lrc";
  import { applySeedColor, DEFAULT_SEED, extractSeedFromImage } from "$lib/md3";
  import { fadeThroughIn, fadeThroughOut } from "$lib/motion";
  import type {
    ChatMessage,
    QueueState,
    RadioSnapshot,
    Track,
    User,
  } from "$lib/types";

  type Tab = "chat" | "queue" | "library" | "likes";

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
  let clockStartMs = $state<number | undefined>(undefined);
  let clockEndMs = $state<number | undefined>(undefined);
  let displayElapsed = $state(0);

  let tuned = $state(false);
  let needsGesture = $state(false);
  let activeAudioTrackId = $state<number | null>(null);
  let pendingAudioTrackId: number | null = null;
  let preloadedTrackId = $state<number | null>(null);
  let clientBufferingNext = $state(false);
  let deckA = $state<HTMLAudioElement | null>(null);
  let deckB = $state<HTMLAudioElement | null>(null);
  let activeDeckIdx = 0;
  let fadeTimer: ReturnType<typeof setInterval> | null = null;
  let fadeOutgoing: HTMLAudioElement | null = null;
  let pendingRetryTimer: ReturnType<typeof setTimeout> | null = null;
  let cleanupPendingListeners: (() => void) | null = null;
  let loadSeq = 0;
  let unlockBound = false;

  const rawSavedVol = typeof localStorage !== "undefined" ? localStorage.getItem("radio_volume") : null;
  const savedVol = rawSavedVol !== null && rawSavedVol.trim() !== "" ? Number(rawSavedVol) : NaN;
  let volume = $state(Number.isFinite(savedVol) && savedVol >= 0 && savedVol <= 1 ? savedVol : 1);
  let muted = $state(typeof localStorage !== "undefined" ? localStorage.getItem("radio_muted") === "1" : false);
  const volPct = $derived(Math.round((muted ? 0 : volume) * 100));

  function effectiveVolume(): number {
    return muted ? 0 : Math.max(0, Math.min(1, volume));
  }

  function applyDeckVolume() {
    if (fadeTimer) return;
    const cur = activeDeck();
    if (cur) cur.volume = effectiveVolume();
  }

  function setVolume(next: number) {
    volume = Math.max(0, Math.min(1, next));
    if (volume > 0 && muted) muted = false;
    try {
      localStorage.setItem("radio_volume", String(volume));
      localStorage.setItem("radio_muted", muted ? "1" : "0");
    } catch {
      /* ignore */
    }
    applyDeckVolume();
  }

  function toggleMute() {
    muted = !muted;
    if (!muted && volume === 0) volume = 0.6;
    try {
      localStorage.setItem("radio_volume", String(volume));
      localStorage.setItem("radio_muted", muted ? "1" : "0");
    } catch {
      /* ignore */
    }
    applyDeckVolume();
  }

  function activeDeck(): HTMLAudioElement | null {
    return activeDeckIdx === 0 ? deckA : deckB;
  }
  function spareDeck(): HTMLAudioElement | null {
    return activeDeckIdx === 0 ? deckB : deckA;
  }

  let coverReady = $state(false);
  let coverError = $state(false);
  type CoverLayer = { id: number; url: string; ready: boolean; seed: string | null };
  let coverLayers = $state<CoverLayer[]>([]);
  let coverPruneTimer: ReturnType<typeof setTimeout> | null = null;
  let lastTrackId = $state<number | null>(null);
  let displayTrack = $state<Track | null>(null);
  let switching = $state(false);
  let waitingForSwitch = $state(false);
  let waitingTimer: ReturnType<typeof setTimeout> | null = null;
  let switchTimer: ReturnType<typeof setTimeout> | null = null;
  let visualSeq = 0;

  let lyrics = $state<LyricLine[]>([]);
  let lyricsLoading = $state(false);
  let activeLyricIdx = $state(-1);
  let lyricsBox = $state<HTMLDivElement | null>(null);

  let tab = $state<Tab>("chat");
  let members = $state<User[]>([]);
  let messages = $state<ChatMessage[]>([]);
  let hasMoreMessages = $state(false);
  let chatInput = $state("");
  let chatBox = $state<HTMLDivElement | null>(null);

  let queueState = $state<QueueState>({ history: [], current: null, requests: [] });
  let libTracks = $state<Track[]>([]);
  let libLoaded = $state(false);
  let libQuery = $state("");

  let snack = $state<string | null>(null);
  let snackTimer: ReturnType<typeof setTimeout> | null = null;

  let ws: WebSocket | null = null;
  let wsRetryTimer: ReturnType<typeof setTimeout> | null = null;
  let wsAttempts = 0;
  let pingTimer: ReturnType<typeof setInterval> | null = null;
  let rafId = 0;
  let lastSyncCheck = 0;

  const isPlaying = $derived(radio.status === "play");
  const isBuffering = $derived(
    radio.status === "loading" ||
      Boolean(radio.loading_next) ||
      clientBufferingNext ||
      waitingForSwitch,
  );
  const currentTrack = $derived(displayTrack);
  const likedByList = $derived(currentTrack?.liked_by ?? []);
  const isLiked = $derived(Boolean(me && likedByList.includes(me.id)));
  const likeCount = $derived(likedByList.length);
  const likedTracks = $derived(
    me ? libTracks.filter((t) => (t.liked_by ?? []).includes(me!.id)) : [],
  );
  const progressPct = $derived(
    radio.duration > 0
      ? Math.max(0, Math.min(100, (displayElapsed / radio.duration) * 100))
      : 0,
  );

  const tabOptions: { value: Tab; label: string }[] = [
    { value: "chat", label: "聊天" },
    { value: "queue", label: "队列" },
    { value: "library", label: "曲库" },
    { value: "likes", label: "喜欢" },
  ];

  function showSnack(msg: string) {
    snack = msg;
    if (snackTimer) clearTimeout(snackTimer);
    snackTimer = setTimeout(() => {
      snack = null;
    }, 2400);
  }

  function serverNowMs(): number {
    return Date.now() + serverOffsetMs;
  }

  function serverTargetElapsed(): number {
    if (radio.status !== "play" || radio.started_at_ms <= 0) {
      return radio.elapsed;
    }
    const sec = (serverNowMs() - radio.started_at_ms) / 1000;
    if (sec < 0) return 0;
    return radio.duration > 0 ? Math.min(radio.duration, sec) : sec;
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

  function clearSwitchTimer() {
    if (switchTimer) {
      clearTimeout(switchTimer);
      switchTimer = null;
    }
  }

  function pushCoverLayer(id: number, url: string | undefined) {
    if (coverPruneTimer) {
      clearTimeout(coverPruneTimer);
      coverPruneTimer = null;
    }
    if (!url) {
      coverLayers = [];
      coverReady = false;
      coverError = true;
      applySeedColor(DEFAULT_SEED);
      return;
    }
    // Deduplicate if already the top layer.
    const top = coverLayers[coverLayers.length - 1];
    if (top && top.id === id && top.url === url) return;
    // Keep at most 2 layers (previous visible underneath, incoming fades cleanly over it).
    const base = top && top.ready ? [top] : coverLayers.slice(-1);
    coverLayers = [...base, { id, url, ready: false, seed: null }];
    coverError = false;
  }

  function markCoverLayerReady(id: number, img: HTMLImageElement) {
    const seed = extractSeedFromImage(img);
    // Defer ready=true by one paint frame so even already-cached images animate opacity 0 -> 1 cleanly!
    requestAnimationFrame(() => {
      const idx = coverLayers.findIndex((l) => l.id === id);
      if (idx === -1) return;
      const isTop = idx === coverLayers.length - 1;
      coverLayers = coverLayers.map((l, i) => (i === idx ? { ...l, ready: true, seed } : l));
      if (isTop) {
        coverReady = true;
        coverError = false;
        applySeedColor(seed);
        if (coverPruneTimer) clearTimeout(coverPruneTimer);
        coverPruneTimer = setTimeout(() => {
          if (coverLayers.length > 1) {
            coverLayers = coverLayers.slice(-1);
          }
          coverPruneTimer = null;
        }, 1050);
      }
    });
  }

  function markCoverLayerError(id: number) {
    const idx = coverLayers.findIndex((l) => l.id === id);
    if (idx === -1) return;
    const isTop = idx === coverLayers.length - 1;
    coverLayers = coverLayers.filter((l) => l.id !== id);
    if (isTop) {
      coverReady = false;
      coverError = true;
      applySeedColor(DEFAULT_SEED);
    }
  }

  function commitTrack(tr: Track) {
    visualSeq++;
    displayTrack = tr;
    pushCoverLayer(tr.id, tr.cover_url);
    void loadLyrics(tr.lyrics_url);
    updateMediaSession(tr);
  }

  // Push incoming track immediately; previous cover layer stays solid underneath at opacity 1
  // while the new cover loads & crossfades in over 480ms (900ms for the blurred ambient backdrop).
  function transitionToTrack(tr: Track) {
    visualSeq++;
    clearSwitchTimer();
    displayTrack = tr;
    pushCoverLayer(tr.id, tr.cover_url);
    void loadLyrics(tr.lyrics_url);
    updateMediaSession(tr);
    switching = false;
  }

  function clearPendingAudio() {
    if (pendingRetryTimer) {
      clearTimeout(pendingRetryTimer);
      pendingRetryTimer = null;
    }
    if (cleanupPendingListeners) {
      cleanupPendingListeners();
      cleanupPendingListeners = null;
    }
    pendingAudioTrackId = null;
    clientBufferingNext = false;
  }

  function stopCrossfade(resetOutgoing = true) {
    if (fadeTimer) {
      clearInterval(fadeTimer);
      fadeTimer = null;
    }
    const out = fadeOutgoing;
    fadeOutgoing = null;
    if (resetOutgoing && out && out !== activeDeck()) {
      out.pause();
      out.volume = effectiveVolume();
      out.removeAttribute("src");
      out.load();
    }
    const cur = activeDeck();
    if (cur) {
      cur.volume = effectiveVolume();
    }
  }

  function preloadNextTrack(nextTr: Track | null | undefined) {
    if (nextTr?.cover_url) {
      const img = new Image();
      img.src = nextTr.cover_url;
    }
    if (fadeTimer || clientBufferingNext) return;
    const spare = spareDeck();
    if (!spare || !nextTr?.audio_url || nextTr.id === activeAudioTrackId) return;
    if (preloadedTrackId === nextTr.id && !spare.error) return;
    preloadedTrackId = nextTr.id;
    spare.pause();
    spare.currentTime = 0;
    spare.volume = effectiveVolume();
    spare.src = nextTr.audio_url;
    spare.preload = "auto";
    spare.load();
  }

  function crossfadeDecks(outgoing: HTMLAudioElement | null, incoming: HTMLAudioElement, ms = 350) {
    stopCrossfade(true);
    const targetGain = effectiveVolume();
    if (!outgoing || outgoing === incoming || outgoing.paused) {
      incoming.volume = targetGain;
      preloadNextTrack(radio.next_track);
      return;
    }
    fadeOutgoing = outgoing;
    incoming.volume = 0;
    const start = Date.now();
    // Use setInterval (not rAF) so crossfades always complete even in background/throttled tabs.
    fadeTimer = setInterval(() => {
      const t = Math.min(1, (Date.now() - start) / ms);
      const gain = effectiveVolume();
      incoming.volume = t * gain;
      outgoing.volume = Math.max(0, (1 - t) * gain);
      if (t >= 1) {
        stopCrossfade(true);
        preloadedTrackId = null;
        preloadNextTrack(radio.next_track);
      }
    }, 20);
  }

  function syncAudioToTrack(forceReload = false) {
    if (!tuned) return;
    const tr = radio.track ?? null;
    const cur = activeDeck();
    if (!tr || !tr.audio_url || radio.status === "stop") {
      clearPendingAudio();
      stopCrossfade(true);
      cur?.pause();
      return;
    }
    // Keep current track playing while server fetches the next track!
    if (radio.status === "loading") {
      return;
    }

    const targetSec = serverTargetElapsed();
    const absUrl = new URL(tr.audio_url, location.href).href;
    const curHasSameSrc = Boolean(
      cur && !cur.error && (cur.currentSrc === absUrl || cur.src === absUrl),
    );
    const needLoad =
      activeAudioTrackId !== tr.id ||
      (forceReload && !curHasSameSrc) ||
      Boolean(cur?.error);

    if (needLoad) {
      // Never cancel/restart an in-flight load for the same track (fixes infinite abort/spinner loop!).
      if (!forceReload && pendingAudioTrackId === tr.id) {
        return;
      }
      clearPendingAudio();
      pendingAudioTrackId = tr.id;
      const outgoing = cur;
      const spare = spareDeck();
      const hasPlayingOutgoing = Boolean(outgoing && !outgoing.paused && outgoing.readyState >= 2);
      // Use spare deck whenever outgoing is playing (so outgoing keeps playing while next buffers!),
      // or when spare already finished preloading this exact track.
      const reusePreloaded = Boolean(
        spare && preloadedTrackId === tr.id && spare.readyState >= 2 && !spare.error,
      );
      const target =
        reusePreloaded && spare
          ? spare
          : hasPlayingOutgoing && spare
            ? spare
            : (cur ?? spare);
      if (!target) {
        pendingAudioTrackId = null;
        return;
      }

      const seq = ++loadSeq;
      let attempt = 0;
      const maxAttempts = 2;

      const startLoadOnTarget = (url: string, mustReload: boolean) => {
        if (mustReload) {
          target.pause();
          target.src = url;
          target.preload = "auto";
          target.load();
        }
        clientBufferingNext = hasPlayingOutgoing || target.readyState < 2;

        let settled = false;
        const cleanup = () => {
          target.removeEventListener("canplay", onReady);
          target.removeEventListener("loadedmetadata", onMeta);
          target.removeEventListener("error", onErr);
          if (pendingRetryTimer) {
            clearTimeout(pendingRetryTimer);
            pendingRetryTimer = null;
          }
          if (cleanupPendingListeners === cleanup) {
            cleanupPendingListeners = null;
          }
        };

        const retryOrFail = (reason: string, err?: unknown) => {
          if (settled || seq !== loadSeq) return;
          settled = true;
          cleanup();
          attempt++;
          if (attempt < maxAttempts) {
            console.warn(`audio retry (${attempt}/${maxAttempts - 1}) for track #${tr.id}: ${reason}`, err);
            const sep = tr.audio_url!.includes("?") ? "&" : "?";
            pendingRetryTimer = setTimeout(() => {
              if (seq !== loadSeq) return;
              startLoadOnTarget(`${tr.audio_url}${sep}_r=${attempt}`, true);
            }, 600);
            return;
          }
          pendingAudioTrackId = null;
          clientBufferingNext = false;
          console.warn(`audio failed for track #${tr.id}: ${reason}`, err);
          if (!hasPlayingOutgoing) {
            tuned = false;
          }
          showSnack("音频暂不可用");
        };

        const tryPlay = () => {
          if (settled || seq !== loadSeq) return;
          settled = true;
          cleanup();

          const pos = serverTargetElapsed();
          if (pos > 0.25 && Number.isFinite(target.duration) && pos < target.duration - 0.5) {
            try {
              target.currentTime = pos;
            } catch {
              /* ignore */
            }
          }
          target.muted = false;
          target.playbackRate = 1.0;

          const hasActivation =
            typeof navigator !== "undefined" &&
            "userActivation" in navigator &&
            navigator.userActivation.hasBeenActive;
          if (!hasActivation && !unlockedDecks) {
            // Proactively show unlock overlay immediately instead of waiting for async loadedmetadata rejection.
            activeAudioTrackId = tr.id;
            pendingAudioTrackId = null;
            clientBufferingNext = false;
            needsGesture = true;
            bindAutoUnlock();
            return;
          }
          target
            .play()
            .then(() => {
              if (seq !== loadSeq) {
                target.pause();
                return;
              }
              if (target !== activeDeck()) {
                activeDeckIdx = activeDeckIdx === 0 ? 1 : 0;
              }
              activeAudioTrackId = tr.id;
              pendingAudioTrackId = null;
              preloadedTrackId = null;
              clientBufferingNext = false;
              unlockedDecks = true;
              tuned = true;
              needsGesture = false;
              unbindAutoUnlock();
              if (outgoing && outgoing !== target) {
                crossfadeDecks(outgoing, target, 350);
              } else {
                stopCrossfade(true);
                target.volume = effectiveVolume();
                preloadNextTrack(radio.next_track);
              }
            })
            .catch((err) => {
              if (seq !== loadSeq) return;
              const name = err && typeof err === "object" ? (err as DOMException).name : "";
              if (name === "AbortError") {
                pendingAudioTrackId = null;
                clientBufferingNext = false;
                return;
              }
              pendingAudioTrackId = null;
              clientBufferingNext = false;
              if (name === "NotAllowedError") {
                activeAudioTrackId = tr.id;
                if (target !== activeDeck()) {
                  activeDeckIdx = activeDeckIdx === 0 ? 1 : 0;
                }
                needsGesture = true;
                bindAutoUnlock();
              } else {
                retryOrFail(`play rejected (${name || "error"})`, err);
              }
            });
        };

        const onReady = () => tryPlay();
        const onMeta = () => {
          // On cold/slow connections, start playing once metadata is ready instead of waiting indefinitely for full canplay.
          if (target.readyState >= 1) tryPlay();
        };
        const onErr = () => retryOrFail("media error", target.error);

        cleanupPendingListeners = cleanup;
        if (target.readyState >= 1 && !target.error) {
          tryPlay();
          return;
        }
        target.addEventListener("canplay", onReady, { once: true });
        target.addEventListener("loadedmetadata", onMeta, { once: true });
        target.addEventListener("error", onErr, { once: true });
        pendingRetryTimer = setTimeout(() => {
          if (target.readyState >= 1 && !target.error) {
            tryPlay();
          } else {
            retryOrFail("buffer timeout");
          }
        }, 12000);
      };

      if (reusePreloaded) {
        startLoadOnTarget(tr.audio_url, false);
      } else {
        startLoadOnTarget(tr.audio_url, true);
      }
      return;
    }

    if (cur && cur.paused && radio.status === "play") {
      const seq = ++loadSeq;
      const resumePlay = () => {
        if (seq !== loadSeq || activeAudioTrackId !== tr.id) return;
        const pos = serverTargetElapsed();
        if (pos > 0.25 && Number.isFinite(cur.duration) && pos < cur.duration - 0.5 && Math.abs(cur.currentTime - pos) > 1.0) {
          try {
            cur.currentTime = pos;
          } catch {
            /* ignore */
          }
        }
        cur.muted = false;
        cur.volume = effectiveVolume();
        cur
          .play()
          .then(() => {
            if (seq !== loadSeq || activeAudioTrackId !== tr.id) return;
            needsGesture = false;
            unbindAutoUnlock();
            stopCrossfade(true);
            cur.muted = false;
        cur.volume = effectiveVolume();
            preloadNextTrack(radio.next_track);
          })
          .catch((err) => {
            if (seq !== loadSeq || activeAudioTrackId !== tr.id) return;
            const name = err && typeof err === "object" ? (err as DOMException).name : "";
            if (name === "AbortError") return;
            if (name === "NotAllowedError") {
              needsGesture = true;
              bindAutoUnlock();
            } else {
              console.warn("audio resume failed:", err);
              tuned = false;
              showSnack("音频暂不可用");
            }
          });
      };
      if (cur.readyState >= 1 && !cur.error) {
        resumePlay();
      } else {
        cur.src = tr.audio_url;
        cur.preload = "auto";
        cur.addEventListener("canplay", resumePlay, { once: true });
        cur.load();
      }
      return;
    }
    if (cur && !cur.paused && cur.readyState >= 2) {
      if (!fadeTimer && Math.abs(cur.volume - effectiveVolume()) > 0.01) {
        cur.muted = false;
        cur.volume = effectiveVolume();
      }
      const drift = targetSec - cur.currentTime;
      const absDrift = Math.abs(drift);
      if (absDrift >= 2.0 || (targetSec < 1.0 && cur.currentTime > 1.0)) {
        try {
          cur.currentTime = targetSec;
        } catch {
          /* ignore */
        }
        cur.playbackRate = 1.0;
      } else if (absDrift >= 0.35) {
        cur.playbackRate = drift > 0 ? 1.02 : 0.98;
      } else if (cur.playbackRate !== 1.0) {
        cur.playbackRate = 1.0;
      }
    }
  }

  function applyRadio(snap: RadioSnapshot) {
    radio = snap;
    if (snap.status === "play" && snap.duration > 0 && snap.started_at_ms > 0) {
      clockStartMs = snap.started_at_ms - serverOffsetMs;
      clockEndMs = clockStartMs + snap.duration * 1000;
    } else {
      clockStartMs = undefined;
      clockEndMs = undefined;
    }
    displayElapsed = serverTargetElapsed();

    const tr = snap.track ?? null;
    if (!tr) {
      clearSwitchTimer();
      switching = false;
      activeAudioTrackId = null;
      if (deckA && tuned) {
        deckA.pause();
        deckA.removeAttribute("src");
      }
      if (deckB && tuned) {
        deckB.pause();
        deckB.removeAttribute("src");
      }
      if (lastTrackId !== null) {
        lastTrackId = null;
        displayTrack = null;
        coverLayers = [];
        coverReady = false;
        coverError = false;
        lyrics = [];
        activeLyricIdx = -1;
        applySeedColor(DEFAULT_SEED);
      }
      return;
    }

    if (lastTrackId === null || tr.id !== lastTrackId) {
      const hadTrack = lastTrackId !== null;
      lastTrackId = tr.id;
      clearWaiting();
      if (hadTrack) {
        transitionToTrack(tr);
      } else {
        commitTrack(tr);
      }
      syncAudioToTrack(hadTrack);
    } else {
      if (tr.lyrics_url && lyrics.length === 0 && !lyricsLoading && displayTrack?.id === tr.id) {
        void loadLyrics(tr.lyrics_url);
      }
      syncAudioToTrack(false);
      if (tuned) preloadNextTrack(snap.next_track);
    }
  }

  function handleCoverLoad(e: Event) {
    const img = e.currentTarget as HTMLImageElement;
    coverReady = true;
    coverError = false;
    applySeedColor(extractSeedFromImage(img));
  }

  function handleCoverError() {
    coverReady = false;
    coverError = true;
    applySeedColor(DEFAULT_SEED);
  }

  // better-lyrics (@braccato/core) per-word animation state:
  // - swipe: soft mask sweep (-0.18 -> 1.18) across solid highlight overlay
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
    const el = displayElapsed - start;
    if (el <= 0) {
      return { swipePct: -20, op: 0, glow: 0, wobble: 0, done: false };
    }
    const p = Math.min(1, el / dur);
    const done = p >= 1;
    // Soft mask center travels from -14% (fully hidden) to 114% (fully lit)
    const swipePct = -14 + p * 128;

    // Glow envelope matching better-lyrics (blooms in quickly, fades smoothly to 0 over max(1.2s, dur * 1.2))
    const glowDur = Math.max(1.2, dur * 1.2);
    const gt = el / glowDur;
    let glow = 0;
    if (gt < 1) {
      glow = gt < 0.14 ? gt / 0.14 : Math.pow(1 - (gt - 0.14) / 0.86, 1.5);
    }

    // Subtle wobble envelope matching better-lyrics (peak at 0.125, settle at 0.75 of 1.0s)
    const wt = el / 1.0;
    let wobble = 0;
    if (wt > 0 && wt < 0.75) {
      wobble = wt < 0.125 ? wt / 0.125 : Math.pow(1 - (wt - 0.125) / 0.625, 1.4);
    }

    return { swipePct, op: 1, glow, wobble, done };
  }

  function scrollLyricIntoBox(idx: number, behavior: ScrollBehavior = "smooth") {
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

  async function loadLyrics(url?: string) {
    activeLyricIdx = -1;
    if (!url) {
      lyrics = [];
      lyricsLoading = false;
      return;
    }
    lyricsLoading = true;
    lyrics = [];
    try {
      const resp = await fetch(url, { credentials: "same-origin" });
      if (!resp.ok) return;
      lyrics = parseLRC(await resp.text());
      await tick();
      if (lyrics.length > 0) {
        scrollLyricIntoBox(0, "instant" as ScrollBehavior);
      }
    } catch {
      lyrics = [];
    } finally {
      lyricsLoading = false;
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
      navigator.mediaSession.setActionHandler("play", () => setTuned(true));
      navigator.mediaSession.setActionHandler("pause", () => setTuned(false));
      navigator.mediaSession.setActionHandler("nexttrack", () => sendPlayer("next"));
      navigator.mediaSession.setActionHandler("previoustrack", () => sendPlayer("prev"));
    } catch {
      /* ignore */
    }
  }

  let unlockedDecks = false;

  // Unlock BOTH <audio> elements synchronously inside the very first user gesture.
  // Crucial for Safari / iOS / strict Firefox where unlocking deckA alone leaves deckB blocked on crossfade!
  function unlockBothDecks() {
    if (unlockedDecks) return;
    const SILENT_WAV = "data:audio/wav;base64,UklGRigAAABXQVZFZm10IBIAAAABAAEARKwAAIhYAQACABAAAABkYXRhAgAAAAEA";
    for (const el of [deckA, deckB]) {
      if (!el) continue;
      // Only use silent WAV on empty decks; decks that already hold track src are played directly by setTuned(true).
      if (el.getAttribute("src")) continue;
      el.src = SILENT_WAV;
      el.muted = true;
      const pr = el.play();
      if (pr && typeof pr.then === "function") {
        pr.then(() => {
          if (el.src === SILENT_WAV) {
            el.pause();
            el.removeAttribute("src");
            el.load();
          }
          el.muted = false;
        }).catch(() => {
          if (el.src === SILENT_WAV) {
            el.removeAttribute("src");
            el.load();
          }
          el.muted = false;
        });
      } else {
        el.muted = false;
      }
    }
    unlockedDecks = true;
  }

  function onFirstGesture() {
    unbindAutoUnlock();
    unlockBothDecks();
    setTuned(true);
  }

  function bindAutoUnlock() {
    if (unlockBound || typeof window === "undefined") return;
    unlockBound = true;
    window.addEventListener("click", onFirstGesture, { capture: true, once: true });
    window.addEventListener("keydown", onFirstGesture, { capture: true, once: true });
  }

  function unbindAutoUnlock() {
    if (!unlockBound || typeof window === "undefined") return;
    unlockBound = false;
    window.removeEventListener("click", onFirstGesture, { capture: true });
    window.removeEventListener("keydown", onFirstGesture, { capture: true });
  }

  function setTuned(next: boolean) {
    if (!deckA && !deckB) return;
    if (!next) {
      loadSeq++;
      clearPendingAudio();
      stopCrossfade(false);
      for (const el of [deckA, deckB]) {
        if (!el) continue;
        el.pause();
        el.playbackRate = 1.0;
        el.removeAttribute("src");
        el.load();
      }
      activeAudioTrackId = null;
      preloadedTrackId = null;
      tuned = false;
      return;
    }
    tuned = true;
    const tr = radio.track ?? null;
    if (tr?.audio_url && radio.status === "play") {
      syncAudioToTrack(false);
    }
  }

  function wsSend(payload: Record<string, unknown>) {
    if (ws && ws.readyState === WebSocket.OPEN) {
      ws.send(JSON.stringify(payload));
    }
  }

  function sendPlayer(action: string, extra: Record<string, unknown> = {}) {
    if (action === "next" || action === "play_track" || (action === "prev" && displayElapsed <= 3)) {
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
    if (
      ws &&
      (ws.readyState === WebSocket.OPEN ||
        ws.readyState === WebSocket.CONNECTING)
    ) {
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
        const t1 = Date.now();
        const rtt = Math.max(0, t1 - msg.t0);
        serverOffsetMs = msg.server_now_ms - (msg.t0 + rtt / 2);
        const cur = activeDeck();
        if (radio.status === "play" && radio.duration > 0 && radio.started_at_ms > 0 && (!tuned || !cur || cur.paused)) {
          clockStartMs = radio.started_at_ms - serverOffsetMs;
          clockEndMs = clockStartMs + radio.duration * 1000;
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
        if (msg.radio) {
          applyRadio(msg.radio as RadioSnapshot);
        }
        members = (msg.members as User[]) ?? [];
        const initMsgs = (msg.messages as ChatMessage[]) ?? [];
        messages = initMsgs;
        hasMoreMessages = initMsgs.length >= 80;
        // Preload queue & library silently so switching tabs never flashes empty placeholders.
        void loadQueue();
        void loadLibrary();
        wsReady = true;
        loading = false;
        await tick();
        scrollChatBottom();
        if (radio.status === "play" && !tuned) {
          setTuned(true);
        }
      } else if (msg.type === "radio" && msg.radio) {
        applyRadio(msg.radio as RadioSnapshot);
        if (tab === "queue") void loadQueue();
      } else if (msg.type === "likes" && typeof msg.track_id === "number") {
        const likedBy = (msg.liked_by as string[]) ?? [];
        if (displayTrack?.id === msg.track_id) {
          displayTrack = { ...displayTrack, liked_by: likedBy };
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
        await tick();
        scrollChatBottom();
      }
    });
    sock.addEventListener("close", () => {
      ws = null;
      const delay = Math.min(15000, 1500 * Math.pow(1.6, wsAttempts++));
      wsRetryTimer = setTimeout(connectWS, delay);
    });
  }

  function scrollChatBottom() {
    if (!chatBox) return;
    chatBox.scrollTop = chatBox.scrollHeight;
  }

  async function loadOlderMessages() {
    if (messages.length === 0) return;
    const before = messages[0].id;
    const resp = await fetch(`/api/messages?before=${before}`, {
      credentials: "same-origin",
    });
    if (!resp.ok) return;
    const data = await resp.json();
    const older = (data.messages as ChatMessage[]) ?? [];
    hasMoreMessages = older.length >= 80;
    if (older.length > 0) {
      messages = [...older, ...messages];
    }
  }

  function submitChat(e: SubmitEvent) {
    e.preventDefault();
    const body = chatInput.trim();
    if (!body) return;
    wsSend({ type: "chat", body });
    chatInput = "";
  }

  async function loadQueue() {
    try {
      const resp = await fetch("/api/queue", { credentials: "same-origin" });
      if (!resp.ok) return;
      const data = await resp.json();
      queueState = {
        history: (data.history as Track[]) ?? [],
        current: (data.current as Track | null) ?? null,
        requests: (data.requests as Track[]) ?? [],
      };
    } catch {
      /* ignore */
    }
  }

  async function loadLibrary() {
    const q = libQuery.trim();
    const url = q ? `/api/library?q=${encodeURIComponent(q)}` : "/api/library";
    try {
      const resp = await fetch(url, { credentials: "same-origin" });
      if (!resp.ok) return;
      const data = await resp.json();
      libTracks = (data.tracks as Track[]) ?? [];
      libLoaded = true;
    } catch {
      /* ignore */
    }
  }

  function switchTab(next: Tab) {
    tab = next;
    if (next === "queue") void loadQueue();
    if (next === "library" || next === "likes") void loadLibrary();
  }

  onMount(async () => {
    const params = new URLSearchParams(location.search);
    const errTitle = params.get("auth_error");
    if (errTitle) {
      authError = {
        title: errTitle,
        detail: params.get("detail") ?? "",
      };
      history.replaceState({}, "", "/");
    }

    try {
      const resp = await fetch("/api/me", { credentials: "same-origin" });
      if (resp.ok) {
        const data = await resp.json();
        me = data.user as User;
        connectWS();
        // Safety fallback so a slow/blocked WebSocket never strands the user on the splash screen.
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

    const tickFrame = (ts: number) => {
      const cur = activeDeck();
      if (
        tuned &&
        cur &&
        !cur.paused &&
        activeAudioTrackId === radio.track?.id &&
        Number.isFinite(cur.currentTime)
      ) {
        displayElapsed = cur.currentTime;
        const now = Date.now();
        const effectiveDuration =
          radio.duration > 0
            ? radio.duration
            : Number.isFinite(cur.duration) && cur.duration > 0
              ? cur.duration
              : 0;
        if (effectiveDuration > 0) {
          const expectedStart = now - displayElapsed * 1000;
          const durMs = effectiveDuration * 1000;
          if (
            clockStartMs === undefined ||
            clockEndMs === undefined ||
            Math.abs(expectedStart - clockStartMs) > 250 ||
            Math.abs(clockEndMs - clockStartMs - durMs) > 250
          ) {
            clockStartMs = expectedStart;
            clockEndMs = expectedStart + durMs;
          }
        }
        if (ts - lastSyncCheck > 500) {
          lastSyncCheck = ts;
          syncAudioToTrack(false);
        }
      } else {
        displayElapsed = serverTargetElapsed();
      }
      if (lyrics.length > 0) {
        let idx = -1;
        for (let i = 0; i < lyrics.length; i++) {
          if (lyrics[i].time <= displayElapsed) idx = i;
          else break;
        }
        if (idx !== activeLyricIdx) {
          activeLyricIdx = idx;
          scrollLyricIntoBox(idx >= 0 ? idx : 0, "smooth");
        }
      }
      rafId = requestAnimationFrame(tickFrame);
    };
    rafId = requestAnimationFrame(tickFrame);
  });

  onDestroy(() => {
    unbindAutoUnlock();
    clearWaiting();
    clearSwitchTimer();
    if (coverPruneTimer) clearTimeout(coverPruneTimer);
    if (wsFallbackTimer) clearTimeout(wsFallbackTimer);
    if (pingTimer) clearInterval(pingTimer);
    if (wsRetryTimer) clearTimeout(wsRetryTimer);
    if (snackTimer) clearTimeout(snackTimer);
    clearPendingAudio();
    stopCrossfade(false);
    if (rafId) cancelAnimationFrame(rafId);
    ws?.close();
  });
</script>

  <audio bind:this={deckA} preload="auto" playsinline></audio>
  <audio bind:this={deckB} preload="auto" playsinline></audio>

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
      <ShapeBadge
        shape="cookie9"
        size={76}
        class="text-[var(--md-primary-container)]"
      >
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
  <!-- Ambient enlarged blurred album cover backdrop (group opacity avoids pop when outgoing layer prunes!) -->
  <div class="pointer-events-none fixed inset-0 z-0 overflow-hidden bg-[var(--md-canvas)]" aria-hidden="true">
    <div class="absolute inset-0 opacity-75">
      {#each coverLayers as layer (layer.id)}
        <img
          src={layer.url}
          alt=""
          class="ambient-cover absolute inset-0 h-full w-full object-cover transition-opacity duration-[900ms] ease-out {layer.ready ? 'opacity-100' : 'opacity-0'}"
        />
      {/each}
    </div>
    <!-- Seed-color atmospheric wash lifts dark-margin covers (like Bella Donna) without blowing out bright covers -->
    <div
      class="absolute inset-0"
      style:background="radial-gradient(ellipse 60% 55% at 18% 24%, rgba(var(--ambient-rgb), 0.28), transparent 72%), radial-gradient(ellipse 55% 55% at 84% 78%, rgba(var(--ambient-rgb), 0.20), transparent 72%)"
    ></div>
    <div
      class="absolute inset-0"
      style:background="linear-gradient(180deg, color-mix(in oklch, var(--md-canvas) 28%, transparent) 0%, color-mix(in oklch, var(--md-canvas) 48%, transparent) 100%)"
    ></div>
  </div>

  <div
    in:fade={{ duration: 280, easing: cubicOut }}
    class="relative z-10 grid min-h-dvh grid-cols-1 gap-4 p-3 sm:p-4 lg:h-dvh lg:grid-cols-[340px_minmax(0,1fr)_340px] lg:overflow-hidden xl:grid-cols-[380px_minmax(0,1fr)_364px] xl:gap-6 xl:p-6"
  >
    <!-- Column 1: Floating Now Playing Deck (directly over glowing cover backdrop) -->
    <div class="flex min-h-0 min-w-0 flex-col gap-2 sm:gap-3.5">
      <header class="flex h-[44px] shrink-0 items-center justify-between px-1">
        <span class="font-display text-[20px] tracking-tight drop-shadow-[0_2px_10px_rgba(0,0,0,0.35)]">
          伊布电台
        </span>

        <div class="flex items-center gap-1.5">
          <!-- Desktop-only expandable floating volume pill (speaker stays anchored right; slider expands left) -->
          <div class="vol-pill md-float-pill hidden h-[32px] flex-row-reverse items-center rounded-full sm:inline-flex">
            <button
              type="button"
              onclick={(e) => {
                toggleMute();
                (e.currentTarget as HTMLButtonElement).blur();
              }}
              aria-label={muted || volume === 0 ? "取消静音" : "静音"}
              title={muted || volume === 0 ? "取消静音" : `音量 ${volPct}%`}
              class="md-focus grid h-[32px] w-[32px] shrink-0 cursor-pointer place-items-center rounded-full border-none bg-transparent text-[var(--md-on-surface)]/85"
            >
              {#if muted || volume === 0}
                <VolumeX class="h-3.5 w-3.5" />
              {:else if volume < 0.5}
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
                value={muted ? 0 : volume}
                oninput={(e) => setVolume(Number((e.currentTarget as HTMLInputElement).value))}
                onpointerup={(e) => (e.currentTarget as HTMLInputElement).blur()}
                aria-label="音量"
                style:--vol-pct="{volPct}%"
                class="vol-slider"
              />
            </div>
          </div>

          <span
            class="md-float-pill tabular inline-flex h-[32px] items-center gap-1.5 rounded-full px-3 text-[12.5px] font-medium text-[var(--md-on-surface)]/85"
            title="在线听众"
          >
            <Users class="h-3.5 w-3.5" />
            <span>{members.length}</span>
          </span>
        </div>
      </header>

      <section class="flex min-h-0 flex-1 flex-col items-center justify-center gap-3 px-2 py-1 sm:gap-6 sm:px-3 sm:py-4">
        <div class="relative mx-auto aspect-square w-full max-w-[136px] shrink-0 sm:max-w-[240px] lg:max-w-[320px]">
          <div
            class="absolute inset-0 grid place-items-center transition-opacity duration-500 ease-out {coverLayers.some((l) => l.ready) ? 'pointer-events-none opacity-0' : 'opacity-100'}"
            aria-hidden={coverLayers.some((l) => l.ready)}
          >
            <ShapeBadge
              shape="flower"
              size={120}
              class="text-[var(--md-surface-low)]/80 sm:scale-125 lg:scale-165"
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
              class="md-cover-shadow absolute inset-0 h-full w-full rounded-[18px] object-cover transition-[opacity,transform] duration-[520ms] ease-out sm:rounded-[24px] {layer.ready ? 'scale-100 opacity-100' : 'scale-[1.02] opacity-0'}"
            />
          {/each}
        </div>

        <div class="flex w-full max-w-[320px] min-w-0 flex-col items-center gap-3.5 text-center sm:gap-5">
          <div class="md-crossfade-stack w-full">
            {#key currentTrack?.id ?? 0}
              <div
                in:fade={{ duration: 320, easing: cubicOut }}
                out:fade={{ duration: 200, easing: cubicIn }}
                class="flex w-full flex-col gap-0.5 sm:gap-1"
              >
                <h1 class="font-display m-0 line-clamp-2 text-[19px] leading-snug tracking-tight break-words drop-shadow-[0_2px_12px_rgba(0,0,0,0.35)] sm:text-[24px]">
                  {currentTrack?.title ?? "—"}
                </h1>
                {#if currentTrack?.artist}
                  <p class="m-0 truncate text-[13.5px] font-medium text-[var(--md-on-surface)]/80 sm:text-[15px]">
                    {currentTrack.artist}
                  </p>
                {/if}
                {#if currentTrack?.album}
                  <p class="m-0 hidden truncate text-[12.5px] text-[var(--md-on-surface-muted)]/85 sm:block">
                    {currentTrack.album}
                  </p>
                {/if}
              </div>
            {/key}
          </div>

          <div class="flex w-full flex-col gap-1.5">
            <div class="transition-opacity duration-300 {isBuffering ? 'animate-pulse opacity-65' : 'opacity-100'}">
              <WavyProgressBar
                value={progressPct}
                startMs={clockStartMs}
                endMs={clockEndMs}
                playing={isPlaying && !switching}
                ariaLabel={currentTrack ? `${currentTrack.title} 播放进度` : "播放进度"}
              />
            </div>
            <div class="tabular flex items-center justify-between text-[12px] font-medium text-[var(--md-on-surface)]/70">
              <span>{currentTrack ? fmtTime(displayElapsed) : "-:--"}</span>
              {#if isBuffering}
                <span class="inline-flex items-center gap-1.5 text-[11px] text-[var(--md-primary)]/85">
                  <span class="h-1.5 w-1.5 animate-pulse rounded-full bg-[var(--md-primary)]"></span>
                  缓冲中
                </span>
              {/if}
              <span>{currentTrack && radio.duration > 0 ? fmtTime(radio.duration) : "-:--"}</span>
            </div>
          </div>

          <!-- Minimal floating controls: [Prev | Next] + [Like] -->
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
                class="md-state md-focus md-morph-btn tabular inline-flex h-[42px] min-w-[46px] cursor-pointer items-center justify-center gap-1.5 border-none px-3.5 text-[13px] font-bold {isLiked
                  ? 'is-selected bg-[var(--md-primary-container)]/85 text-[var(--md-on-primary-container)] shadow-[0_6px_20px_-6px_rgba(0,0,0,0.45)]'
                  : 'md-float-pill text-[var(--md-on-surface)]/85'}"
              >
                <Heart class="h-4 w-4 {isLiked ? 'fill-current' : ''}" />
                {#if likeCount > 0}
                  <span>{likeCount}</span>
                {/if}
              </button>
            {/if}
          </div>
        </div>
      </section>
    </div>

    <!-- Column 2: Open Floating KTV Lyrics Stage (directly over glowing cover backdrop) -->
    <section class="flex h-[clamp(220px,38dvh,340px)] min-w-0 flex-col overflow-hidden lg:h-auto lg:min-h-0">
      <div
        bind:this={lyricsBox}
        class="lyrics-mask lyrics-scroller flex min-h-0 flex-1 flex-col items-center gap-3 overflow-x-hidden overflow-y-auto px-4 text-center transition-opacity duration-300 sm:gap-5 sm:px-6 {lyricsLoading ? 'opacity-0' : 'opacity-100'}"
      >
        {#if lyrics.length === 0}
          {#if !lyricsLoading}
            <p class="my-auto text-center text-[15px] text-[var(--md-on-surface)]/50">
              暂无歌词
            </p>
          {/if}
        {:else}
          <div class="lyrics-pad" aria-hidden="true"></div>
          {#each lyrics as line, i (line.time + '-' + i)}
            <p
              data-lyric
              class="lyric-line m-0 max-w-[26ch] break-words text-center leading-tight {i === activeLyricIdx
                ? 'scale-100 text-[22px] font-bold opacity-100 sm:text-[26px] lg:text-[28px] xl:text-[34px]'
                : 'scale-[0.96] text-[16px] font-medium text-[var(--md-on-surface)]/75 opacity-42 sm:text-[18px] lg:text-[20px] xl:text-[23px]'}"
            >
              {#if i === activeLyricIdx && line.words}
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
                <span class={i === activeLyricIdx ? 'bl-line-active' : ''}>{line.text}</span>
              {/if}
            </p>
          {/each}
          <div class="lyrics-pad" aria-hidden="true"></div>
        {/if}
      </div>
    </section>

    <!-- Column 3: Floating M3E Supporting Pane (聊天 | 队列 | 曲库 | 喜欢) -->
    <aside class="md-float-pane flex h-[68dvh] max-h-[600px] min-h-[380px] min-w-0 flex-col overflow-hidden rounded-[var(--md-shape-xl)] lg:h-auto lg:max-h-none lg:min-h-0">
      <div class="shrink-0 p-3.5 pb-2.5">
        <SegmentedControl
          options={tabOptions}
          value={tab}
          onchange={switchTab}
          fullWidth
          size="md"
          tone="secondary"
          ariaLabel="侧栏视图"
        />
      </div>

      <div class="md-crossfade-stack min-h-0 flex-1 overflow-hidden">
        {#if tab === "chat"}
          <section
            in:fadeThroughIn
            out:fadeThroughOut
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

            <div bind:this={chatBox} class="min-h-0 flex-1 overflow-y-auto px-3 pb-3">
              {#if hasMoreMessages}
                <button
                  type="button"
                  onclick={loadOlderMessages}
                  {@attach ripple}
                  class="md-state md-focus mx-auto mb-3 flex h-[32px] cursor-pointer items-center rounded-full border-none bg-[var(--md-secondary-container)] px-3.5 text-[12px] font-bold text-[var(--md-on-secondary-container)]"
                >
                  加载更早
                </button>
              {/if}
              <div class="flex flex-col gap-2.5">
                {#each messages as m (m.id)}
                  {const mine = $derived(me && m.user_id === me.id)}
                  {#if m.kind === "system"}
                    <div class="self-center rounded-full bg-[var(--md-surface)] px-3 py-1 text-[11.5px] text-[var(--md-on-surface-muted)]">
                      {m.body}
                    </div>
                  {:else}
                    <div class="flex flex-col gap-0.5 {mine ? 'items-end' : 'items-start'}">
                      <span class="px-1 text-[11.5px] font-bold text-[var(--md-on-surface-muted)]">
                        {m.user_name}
                      </span>
                      <div
                        class="max-w-[90%] break-words px-3.5 py-2 text-[13.5px] leading-snug {mine
                          ? 'rounded-[18px_6px_18px_18px] bg-[var(--md-primary-container)]/85 text-[var(--md-on-primary-container)]'
                          : 'rounded-[6px_18px_18px_18px] bg-[var(--md-surface-high)]/72 text-[var(--md-on-surface)]'}"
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
          <!-- True radio queue: History (last 20) + Now + FIFO Requests -->
          <section
            in:fadeThroughIn
            out:fadeThroughOut
            class="flex min-h-0 flex-col overflow-hidden"
          >
            <div class="min-h-0 flex-1 space-y-4 overflow-y-auto px-3 pb-4">
              {#if queueState.history.length > 0}
                <div class="space-y-1.5">
                  <div class="px-2 text-[11.5px] font-bold text-[var(--md-on-surface-muted)]/75">
                    历史
                  </div>
                  <div class="md-seg-list opacity-75">
                    {#each queueState.history as tr, i (tr.id + '-h-' + i)}
                      <button
                        type="button"
                        onclick={() => sendPlayer("play_track", { track_id: tr.id })}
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
                <div class="space-y-1.5">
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
                          onclick={() => sendPlayer("play_track", { track_id: tr.id })}
                          class="flex min-w-0 flex-1 cursor-pointer flex-col gap-0.5 border-none bg-transparent p-0 text-left"
                        >
                          <span class="truncate text-[13.5px] font-medium">{tr.title}</span>
                          <span class="truncate text-[11.5px] text-[var(--md-on-surface-muted)]">
                            {tr.artist || "—"}{tr.album ? ` · ${tr.album}` : ""}
                          </span>
                        </button>
                        <button
                          type="button"
                          onclick={() => sendPlayer("remove_pos", { pos: i })}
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
        {:else if tab === "library"}
          <!-- Click any track row to request to queue tail (no + button!) -->
          <section
            in:fadeThroughIn
            out:fadeThroughOut
            class="flex min-h-0 flex-col overflow-hidden"
          >
            <div class="flex shrink-0 items-center gap-1.5 px-3 pb-2.5">
              <div
                class="flex h-[44px] min-w-0 flex-1 items-center gap-2 rounded-full bg-[var(--md-surface-high)] pr-1.5 pl-3.5 transition-[box-shadow] duration-[var(--md-motion-effects-fast-dur)] focus-within:ring-2 focus-within:ring-[var(--md-secondary)]/70"
              >
                <Search class="h-4 w-4 shrink-0 text-[var(--md-on-surface-muted)]" />
                <input
                  type="search"
                  bind:value={libQuery}
                  oninput={() => void loadLibrary()}
                  placeholder="搜索…"
                  class="min-w-0 flex-1 border-none bg-transparent text-[13.5px] text-[var(--md-on-surface)] outline-none placeholder:text-[var(--md-on-surface-muted)]/80"
                />
                {#if libQuery}
                  <button
                    type="button"
                    onclick={() => {
                      libQuery = "";
                      void loadLibrary();
                    }}
                    aria-label="清除搜索"
                    class="md-state md-focus grid h-[30px] w-[30px] shrink-0 cursor-pointer place-items-center rounded-full border-none bg-transparent text-[var(--md-on-surface-muted)]"
                  >
                    <X class="h-3.5 w-3.5" />
                  </button>
                {/if}
              </div>
              <button
                type="button"
                onclick={() => void loadLibrary()}
                aria-label="刷新"
                title="刷新"
                {@attach ripple}
                class="md-state md-focus grid h-[40px] w-[40px] shrink-0 cursor-pointer place-items-center rounded-full border-none bg-transparent text-[var(--md-on-surface-muted)]"
              >
                <RefreshCw class="h-4 w-4" />
              </button>
            </div>
            <div class="min-h-0 flex-1 overflow-y-auto px-3 pb-3.5">
              {#if libTracks.length === 0}
                {#if libLoaded}
                  <p class="mt-10 text-center text-[13px] text-[var(--md-on-surface-muted)]">
                    暂无曲目
                  </p>
                {/if}
              {:else}
                <div class="md-seg-list">
                  {#each libTracks as tr (tr.id)}
                    {const trLiked = $derived(Boolean(me && (tr.liked_by ?? []).includes(me.id)))}
                    <button
                      type="button"
                      onclick={() => requestTrack(tr)}
                      class="md-seg-item md-state flex w-full cursor-pointer items-center gap-2.5 border-none bg-[var(--md-surface)] px-3 py-2.5 text-left"
                    >
                      <span class="flex min-w-0 flex-1 flex-col gap-0.5">
                        <span class="truncate text-[13.5px] font-medium">{tr.title}</span>
                        <span class="truncate text-[11.5px] text-[var(--md-on-surface-muted)]">
                          {tr.artist || "—"}{tr.album ? ` · ${tr.album}` : ""}
                        </span>
                      </span>
                      {#if trLiked}
                        <Heart class="h-3.5 w-3.5 shrink-0 fill-current text-[var(--md-primary)]" />
                      {/if}
                    </button>
                  {/each}
                </div>
              {/if}
            </div>
          </section>
        {:else}
          <!-- Likes tab -->
          <section
            in:fadeThroughIn
            out:fadeThroughOut
            class="flex min-h-0 flex-col overflow-hidden"
          >
            <div class="min-h-0 flex-1 overflow-y-auto px-3 pb-3.5">
              {#if likedTracks.length === 0}
                {#if libLoaded}
                  <p class="mt-10 text-center text-[13px] text-[var(--md-on-surface-muted)]">
                    暂无喜欢
                  </p>
                {/if}
              {:else}
                <div class="md-seg-list">
                  {#each likedTracks as tr (tr.id)}
                    <div class="md-seg-item flex items-center gap-2 bg-[var(--md-surface)] px-3 py-2.5">
                      <button
                        type="button"
                        onclick={() => requestTrack(tr)}
                        class="flex min-w-0 flex-1 cursor-pointer flex-col gap-0.5 border-none bg-transparent p-0 text-left"
                      >
                        <span class="truncate text-[13.5px] font-medium">{tr.title}</span>
                        <span class="truncate text-[11.5px] text-[var(--md-on-surface-muted)]">
                          {tr.artist || "—"}{tr.album ? ` · ${tr.album}` : ""}
                        </span>
                      </button>
                      <button
                        type="button"
                        onclick={() => sendPlayer("toggle_like", { track_id: tr.id })}
                        aria-label="取消喜欢"
                        class="md-state md-focus grid h-[30px] w-[30px] shrink-0 cursor-pointer place-items-center rounded-full border-none bg-transparent text-[var(--md-primary)]"
                      >
                        <Heart class="h-3.5 w-3.5 fill-current" />
                      </button>
                    </div>
                  {/each}
                </div>
              {/if}
            </div>
          </section>
        {/if}
      </div>
    </aside>
  </div>

  {#if needsGesture && isPlaying}
    <div
      role="dialog"
      aria-modal="true"
      aria-label="点击任意地方播放"
      tabindex="-1"
      onclick={() => {
        unlockBothDecks();
        setTuned(true);
      }}
      onkeydown={(e) => {
        if (e.key === "Enter" || e.key === " ") {
          e.preventDefault();
          unlockBothDecks();
          setTuned(true);
        }
      }}
      in:fade={{ duration: 220, easing: cubicOut }}
      out:fade={{ duration: 200, easing: cubicIn }}
      class="fixed inset-0 z-50 grid cursor-pointer place-items-center bg-[var(--md-scrim)]/42 p-6"
    >
      <div
        in:scale={{ start: 0.92, duration: 300, easing: cubicOut }}
        out:scale={{ start: 0.96, duration: 180, easing: cubicIn }}
        class="md-float-pill flex flex-col items-center gap-4 rounded-[var(--md-shape-xl)] bg-[var(--md-surface)]/85 px-9 py-7 text-center shadow-[var(--md-modal-shadow)]"
      >
        <ShapeBadge
          shape="cookie9"
          size={60}
          class="text-[var(--md-primary-container)]"
        >
          <Play class="h-6.5 w-6.5 translate-x-[1.5px] fill-current text-[var(--md-on-primary-container)]" />
        </ShapeBadge>
        <h2 class="m-0 text-[18px] font-bold tracking-tight text-[var(--md-on-surface)]">
          点击任意地方播放
        </h2>
      </div>
    </div>
  {/if}

  {#if snack}
    <div
      role="status"
      class="fixed bottom-[calc(20px+env(safe-area-inset-bottom,0px))] left-1/2 z-50 -translate-x-1/2 rounded-[var(--md-shape-md)] bg-[var(--md-inverse-surface)] px-4.5 py-3 text-[13px] font-bold text-[var(--md-inverse-on-surface)] shadow-[var(--md-modal-shadow)]"
    >
      {snack}
    </div>
  {/if}
{/if}
