import type { RadioSnapshot, Track } from "./types";

const SILENT_WAV =
  "data:audio/wav;base64,UklGRigAAABXQVZFZm10IBIAAAABAAEARKwAAIhYAQACABAAAABkYXRhAgAAAAEA";

export interface AudioCallbacks {
  getRadio: () => RadioSnapshot;
  getServerOffsetMs: () => number;
  onError: (msg: string) => void;
  onTrackCommitted?: (track: Track) => void;
}

export class AudioEngine {
  deckA: HTMLAudioElement | null = null;
  deckB: HTMLAudioElement | null = null;

  tuned = $state(false);
  needsGesture = $state(false);
  activeTrackId = $state<number | null>(null);
  bufferingNext = $state(false);

  volume = $state(1);
  muted = $state(false);
  readonly volPct = $derived(Math.round((this.muted ? 0 : this.volume) * 100));

  private activeDeckIdx = 0;
  private pendingTrackId: number | null = null;
  private failedTrackId: number | null = null;
  private preloadedTrackId: number | null = null;
  private preloadedCoverUrl: string | null = null;
  private pendingPreloadTrack: Track | null = null;
  private prefetchAbort: AbortController | null = null;
  private prefetchingTrackId: number | null = null;
  private prefetchedBlob: { trackId: number; url: string } | null = null;
  private activeBlobUrl: string | null = null;
  private currentTrackStartedAt = 0;
  private suppressPauseUntil = 0;
  private externalPauseTimer: ReturnType<typeof setTimeout> | null = null;
  private unlocked = false;
  private unlockBound = false;
  private fadeTimer: ReturnType<typeof setInterval> | null = null;
  private fadeOutgoing: HTMLAudioElement | null = null;
  private retryTimer: ReturnType<typeof setTimeout> | null = null;
  private cleanupPending: (() => void) | null = null;
  private loadSeq = 0;
  private cb: AudioCallbacks;

  constructor(cb: AudioCallbacks) {
    this.cb = cb;
    if (typeof localStorage !== "undefined") {
      const raw = localStorage.getItem("radio_volume");
      const parsed = raw !== null && raw.trim() !== "" ? Number(raw) : NaN;
      this.volume = Number.isFinite(parsed) && parsed >= 0 && parsed <= 1 ? parsed : 1;
      this.muted = localStorage.getItem("radio_muted") === "1";
    }
  }

  isAudiblyPlaying(): boolean {
    const cur = this.activeDeck();
    return Boolean(
      this.tuned && cur && !cur.paused && this.activeTrackId !== null && cur.readyState >= 2,
    );
  }

  activeDeck(): HTMLAudioElement | null {
    return this.activeDeckIdx === 0 ? this.deckA : this.deckB;
  }

  private spareDeck(): HTMLAudioElement | null {
    return this.activeDeckIdx === 0 ? this.deckB : this.deckA;
  }

  effectiveVolume(): number {
    return this.muted ? 0 : Math.max(0, Math.min(1, this.volume));
  }

  private persistVolume() {
    try {
      localStorage.setItem("radio_volume", String(this.volume));
      localStorage.setItem("radio_muted", this.muted ? "1" : "0");
    } catch {
      /* ignore */
    }
  }

  private applyVolume() {
    const cur = this.activeDeck();
    if (cur && !this.fadeTimer) {
      cur.volume = this.effectiveVolume();
    }
  }

  setVolume(next: number) {
    this.volume = Math.max(0, Math.min(1, next));
    if (this.volume > 0 && this.muted) this.muted = false;
    this.persistVolume();
    this.applyVolume();
  }

  toggleMute() {
    this.muted = !this.muted;
    if (!this.muted && this.volume === 0) this.volume = 0.6;
    this.persistVolume();
    this.applyVolume();
  }

  serverTargetElapsed(): number {
    const r = this.cb.getRadio();
    if (r.status !== "play" || r.started_at_ms <= 0) {
      return r.elapsed;
    }
    const sec = (Date.now() + this.cb.getServerOffsetMs() - r.started_at_ms) / 1000;
    if (sec < 0) return 0;
    return r.duration > 0 ? Math.min(r.duration, sec) : sec;
  }

  private onFirstGesture = () => {
    this.unbindAutoUnlock();
    this.unlockDecks();
    this.setTuned(true);
  };

  bindAutoUnlock() {
    if (this.unlockBound || typeof window === "undefined") return;
    this.unlockBound = true;
    window.addEventListener("click", this.onFirstGesture, { capture: true, once: true });
    window.addEventListener("keydown", this.onFirstGesture, { capture: true, once: true });
  }

  unbindAutoUnlock() {
    if (!this.unlockBound || typeof window === "undefined") return;
    this.unlockBound = false;
    window.removeEventListener("click", this.onFirstGesture, { capture: true });
    window.removeEventListener("keydown", this.onFirstGesture, { capture: true });
  }

  // Unlock empty <audio> decks synchronously inside the first user gesture so Safari/iOS/Firefox
  // never block subsequent crossfades onto the spare deck.
  unlockDecks() {
    if (this.unlocked) return;
    for (const el of [this.deckA, this.deckB]) {
      if (!el || el.getAttribute("src")) continue;
      el.src = SILENT_WAV;
      el.muted = true;
      const pr = el.play();
      const reset = () => {
        if (el.src === SILENT_WAV) {
          el.pause();
          el.removeAttribute("src");
          el.load();
        }
        el.muted = false;
      };
      if (pr && typeof pr.then === "function") {
        pr.then(reset).catch(reset);
      } else {
        el.muted = false;
      }
    }
    this.unlocked = true;
  }

  clearPending() {
    if (this.retryTimer) {
      clearTimeout(this.retryTimer);
      this.retryTimer = null;
    }
    if (this.cleanupPending) {
      this.cleanupPending();
      this.cleanupPending = null;
    }
    this.pendingTrackId = null;
    this.bufferingNext = false;
  }

  private markInternalPause(ms = 350) {
    this.suppressPauseUntil = Math.max(this.suppressPauseUntil, Date.now() + ms);
    if (this.externalPauseTimer) {
      clearTimeout(this.externalPauseTimer);
      this.externalPauseTimer = null;
    }
  }

  // Triggered when the OS, Bluetooth headset, phone call, or MediaSession pauses playback externally.
  // Re-shows the smooth "点击任意地方播放" prompt instead of leaving the page silently stuck until refresh.
  pauseForExternal() {
    this.markInternalPause(400);
    this.loadSeq++;
    this.clearPending();
    this.stopCrossfade(true);
    const cur = this.activeDeck();
    if (cur && !cur.paused) {
      cur.pause();
    }
    this.tuned = false;
    this.needsGesture = true;
    this.bindAutoUnlock();
  }

  handleDeckPause(el: HTMLAudioElement) {
    if (el !== this.activeDeck() || el.ended) return;
    if (!this.tuned || this.needsGesture || this.fadeTimer || this.bufferingNext) return;
    if (Date.now() < this.suppressPauseUntil) return;
    if (this.cb.getRadio().status !== "play") return;
    if (this.externalPauseTimer) clearTimeout(this.externalPauseTimer);
    this.externalPauseTimer = setTimeout(() => {
      this.externalPauseTimer = null;
      if (el !== this.activeDeck() || !el.paused || el.ended) return;
      if (!this.tuned || this.needsGesture || this.fadeTimer || this.bufferingNext) return;
      if (Date.now() < this.suppressPauseUntil) return;
      if (this.cb.getRadio().status !== "play") return;
      this.pauseForExternal();
    }, 150);
  }

  stopCrossfade(resetOutgoing = true) {
    if (this.fadeTimer) {
      clearInterval(this.fadeTimer);
      this.fadeTimer = null;
    }
    const out = this.fadeOutgoing;
    this.fadeOutgoing = null;
    if (resetOutgoing && out && out !== this.activeDeck()) {
      this.markInternalPause(350);
      out.pause();
      out.currentTime = 0;
      out.volume = this.effectiveVolume();
    }
    const cur = this.activeDeck();
    if (cur) cur.volume = this.effectiveVolume();
  }

  private revokePrefetchedBlob() {
    if (this.prefetchedBlob) {
      URL.revokeObjectURL(this.prefetchedBlob.url);
      this.prefetchedBlob = null;
    }
  }

  private cancelPrefetch() {
    if (this.prefetchAbort) {
      this.prefetchAbort.abort();
      this.prefetchAbort = null;
    }
    this.prefetchingTrackId = null;
  }

  private setActiveBlob(url: string | null) {
    if (this.activeBlobUrl && this.activeBlobUrl !== url) {
      URL.revokeObjectURL(this.activeBlobUrl);
    }
    this.activeBlobUrl = url;
  }

  private shouldStartAudioPrefetch(elapsedSec: number, durationSec: number): boolean {
    if (this.currentTrackStartedAt > 0 && Date.now() - this.currentTrackStartedAt >= 15000) {
      return true;
    }
    if (elapsedSec >= 15) return true;
    if (durationSec > 0 && durationSec - elapsedSec <= 30) return true;
    return false;
  }

  private fetchNextBlob(nextTr: Track) {
    if (!nextTr.audio_url || nextTr.id === this.activeTrackId) return;
    if (this.prefetchedBlob?.trackId === nextTr.id) return;
    if (this.prefetchingTrackId === nextTr.id) return;

    this.cancelPrefetch();
    this.revokePrefetchedBlob();

    const ac = new AbortController();
    this.prefetchAbort = ac;
    this.prefetchingTrackId = nextTr.id;
    const tid = nextTr.id;
    const audioUrl = nextTr.audio_url;

    void (async () => {
      try {
        const resp = await fetch(audioUrl, {
          credentials: "same-origin",
          signal: ac.signal,
        });
        if (!resp.ok) return;
        const blob = await resp.blob();
        if (ac.signal.aborted || this.prefetchAbort !== ac) return;
        if (this.activeTrackId === tid || this.pendingPreloadTrack?.id !== tid) return;
        const blobUrl = URL.createObjectURL(blob);
        this.prefetchedBlob = { trackId: tid, url: blobUrl };
        // Bind ready Blob URL straight onto the spare deck so playback starts instantaneously on iOS/mobile.
        if (!this.fadeTimer && !this.bufferingNext) {
          const spare = this.spareDeck();
          if (spare) {
            this.preloadedTrackId = tid;
            spare.pause();
            spare.currentTime = 0;
            spare.volume = this.effectiveVolume();
            spare.src = blobUrl;
            spare.preload = "auto";
            spare.load();
          }
        }
      } catch {
        /* ignore abort / transient network error; live Range streaming handles fallback */
      } finally {
        if (this.prefetchAbort === ac) {
          this.prefetchAbort = null;
          this.prefetchingTrackId = null;
        }
      }
    })();
  }

  preloadNext(
    nextTr: Track | null | undefined,
    elapsedSec = this.serverTargetElapsed(),
    durationSec = this.cb.getRadio().duration,
  ) {
    if (nextTr?.cover_url && nextTr.cover_url !== this.preloadedCoverUrl) {
      this.preloadedCoverUrl = nextTr.cover_url;
      const img = new Image();
      img.src = nextTr.cover_url;
    }
    this.pendingPreloadTrack = nextTr ?? null;

    if (!nextTr?.audio_url || nextTr.id === this.activeTrackId) {
      this.cancelPrefetch();
      this.revokePrefetchedBlob();
      this.preloadedTrackId = null;
      return;
    }

    // If the target changed (e.g. a new song was queued), immediately cancel any stale fetch/blob.
    if (this.prefetchingTrackId !== null && this.prefetchingTrackId !== nextTr.id) {
      this.cancelPrefetch();
    }
    if (this.prefetchedBlob && this.prefetchedBlob.trackId !== nextTr.id) {
      this.revokePrefetchedBlob();
    }

    // Defer audio prefetch until playback is stable (>=15s played or <=30s left) to avoid wasting data on rapid skips.
    if (!this.shouldStartAudioPrefetch(elapsedSec, durationSec)) return;
    if (this.fadeTimer || this.bufferingNext) return;
    if (this.prefetchedBlob?.trackId === nextTr.id) {
      const spare = this.spareDeck();
      if (spare && this.preloadedTrackId !== nextTr.id) {
        this.preloadedTrackId = nextTr.id;
        spare.pause();
        spare.currentTime = 0;
        spare.volume = this.effectiveVolume();
        spare.src = this.prefetchedBlob.url;
        spare.preload = "auto";
        spare.load();
      }
      return;
    }
    this.fetchNextBlob(nextTr);
  }

  tickPreload(elapsedSec: number, durationSec: number) {
    if (!this.tuned || this.fadeTimer || this.bufferingNext) return;
    const nextTr = this.pendingPreloadTrack ?? this.cb.getRadio().next_track ?? null;
    if (!nextTr?.audio_url || nextTr.id === this.activeTrackId) return;
    if (this.prefetchedBlob?.trackId === nextTr.id || this.prefetchingTrackId === nextTr.id) {
      return;
    }
    if (this.shouldStartAudioPrefetch(elapsedSec, durationSec)) {
      this.fetchNextBlob(nextTr);
    }
  }

  private crossfade(outgoing: HTMLAudioElement | null, incoming: HTMLAudioElement, ms = 350) {
    this.stopCrossfade(true);
    if (!outgoing || outgoing === incoming || outgoing.paused) {
      incoming.volume = this.effectiveVolume();
      this.preloadNext(this.pendingPreloadTrack ?? this.cb.getRadio().next_track);
      return;
    }
    this.fadeOutgoing = outgoing;
    incoming.volume = 0;
    const start = Date.now();
    // setInterval completes reliably even when the tab is backgrounded / rAF-throttled.
    this.fadeTimer = setInterval(() => {
      const t = Math.min(1, (Date.now() - start) / ms);
      const gain = this.effectiveVolume();
      incoming.volume = t * gain;
      outgoing.volume = Math.max(0, (1 - t) * gain);
      if (t >= 1) {
        this.stopCrossfade(true);
        this.preloadedTrackId = null;
        this.preloadNext(this.pendingPreloadTrack ?? this.cb.getRadio().next_track);
      }
    }, 20);
  }

  setTuned(next: boolean) {
    if (!this.deckA && !this.deckB) return;
    if (!next) {
      this.markInternalPause(400);
      this.loadSeq++;
      this.clearPending();
      this.stopCrossfade(false);
      this.cancelPrefetch();
      this.revokePrefetchedBlob();
      this.setActiveBlob(null);
      for (const el of [this.deckA, this.deckB]) {
        if (!el) continue;
        el.pause();
        el.playbackRate = 1.0;
        el.removeAttribute("src");
        el.load();
      }
      this.activeTrackId = null;
      this.failedTrackId = null;
      this.preloadedTrackId = null;
      this.pendingPreloadTrack = null;
      this.currentTrackStartedAt = 0;
      this.tuned = false;
      return;
    }
    this.markInternalPause(350);
    this.failedTrackId = null;
    this.needsGesture = false;
    this.tuned = true;
    const r = this.cb.getRadio();
    if (r.track?.audio_url && r.status === "play") {
      this.sync(false);
    }
  }

  reset() {
    this.markInternalPause(400);
    this.activeTrackId = null;
    this.currentTrackStartedAt = 0;
    this.pendingPreloadTrack = null;
    this.clearPending();
    this.stopCrossfade(false);
    this.cancelPrefetch();
    this.revokePrefetchedBlob();
    this.setActiveBlob(null);
    for (const el of [this.deckA, this.deckB]) {
      if (!el) continue;
      el.pause();
      el.removeAttribute("src");
    }
  }

  sync(forceReload = false) {
    if (!this.tuned || (!forceReload && this.needsGesture)) return;
    const r = this.cb.getRadio();
    const tr = r.track ?? null;
    const cur = this.activeDeck();
    if (!tr || !tr.audio_url || r.status === "stop") {
      this.markInternalPause(400);
      this.clearPending();
      this.stopCrossfade(true);
      cur?.pause();
      return;
    }
    // Keep current track playing while server fetches the next track.
    if (r.status === "loading") return;

    const absUrl = new URL(tr.audio_url, location.href).href;
    const curHasSameSrc = Boolean(
      cur && !cur.error && (cur.currentSrc === absUrl || cur.src === absUrl),
    );
    const needLoad =
      this.activeTrackId !== tr.id ||
      (forceReload && !curHasSameSrc) ||
      Boolean(cur?.error);

    if (needLoad) {
      if (!forceReload && this.failedTrackId === tr.id) return;
      // Guard against a stale pendingTrackId if no active listener/timer exists.
      if (!forceReload && this.pendingTrackId === tr.id && (this.cleanupPending || this.retryTimer)) {
        return;
      }
      this.failedTrackId = null;
      this.markInternalPause(400);
      this.clearPending();
      this.pendingTrackId = tr.id;
      const outgoing = cur;
      const spare = this.spareDeck();
      const hasPlayingOutgoing = Boolean(outgoing && !outgoing.paused && outgoing.readyState >= 2);
      const prefetched =
        this.prefetchedBlob?.trackId === tr.id ? this.prefetchedBlob.url : null;
      // If a background Blob fetch for this exact track is still running, abort it and stream immediately via Range.
      if (!prefetched && this.prefetchingTrackId === tr.id) {
        this.cancelPrefetch();
      }
      const spareSrc = spare ? spare.currentSrc || spare.src : "";
      const spareMatches = Boolean(
        spare && !spare.error && (spareSrc === absUrl || (prefetched !== null && spareSrc === prefetched)),
      );
      const reusePreloaded = Boolean(
        spare && this.preloadedTrackId === tr.id && spareMatches,
      );
      const resolvedSrc = prefetched ?? tr.audio_url;
      const nextActiveBlob = prefetched;
      const target =
        reusePreloaded && spare
          ? spare
          : hasPlayingOutgoing && spare
            ? spare
            : (cur ?? spare);
      if (!target) {
        this.pendingTrackId = null;
        return;
      }

      const seq = ++this.loadSeq;
      let attempt = 0;
      const maxAttempts = 2;

      const startLoad = (url: string, mustReload: boolean) => {
        if (mustReload) {
          target.pause();
          target.src = url;
          target.preload = "auto";
          target.load();
        }
        this.bufferingNext = hasPlayingOutgoing || target.readyState < 2;

        let settled = false;
        const cleanup = () => {
          target.removeEventListener("canplay", onReady);
          target.removeEventListener("loadedmetadata", onMeta);
          target.removeEventListener("error", onErr);
          if (this.retryTimer) {
            clearTimeout(this.retryTimer);
            this.retryTimer = null;
          }
          if (this.cleanupPending === cleanup) this.cleanupPending = null;
        };

        const retryOrFail = (reason: string, err?: unknown) => {
          if (settled || seq !== this.loadSeq) return;
          settled = true;
          cleanup();
          attempt++;
          if (attempt < maxAttempts) {
            console.warn(`audio retry (${attempt}/${maxAttempts - 1}) for track #${tr.id}: ${reason}`, err);
            const sep = tr.audio_url!.includes("?") ? "&" : "?";
            this.retryTimer = setTimeout(() => {
              if (seq !== this.loadSeq) return;
              startLoad(`${tr.audio_url}${sep}_r=${attempt}`, true);
            }, 600);
            return;
          }
          this.pendingTrackId = null;
          this.failedTrackId = tr.id;
          this.bufferingNext = false;
          console.warn(`audio failed for track #${tr.id}: ${reason}`, err);
          // Keep tuned=true so subsequent tracks auto-recover without requiring a page refresh.
          this.cb.onTrackCommitted?.(tr);
          this.cb.onError("音频暂不可用");
        };

        const tryPlay = () => {
          if (settled || seq !== this.loadSeq) return;
          settled = true;
          cleanup();

          const pos = this.serverTargetElapsed();
          // Skip seeking on fresh track starts (<2s) to avoid canceling the browser's opening Range stream;
          // playbackRate smoothly catches up any sub-2s offset within a few seconds.
          if (pos > 2.0 && Number.isFinite(target.duration) && pos < target.duration - 0.5) {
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
          if (!hasActivation && !this.unlocked) {
            this.activeTrackId = tr.id;
            this.pendingTrackId = null;
            this.bufferingNext = false;
            this.needsGesture = true;
            this.bindAutoUnlock();
            this.cb.onTrackCommitted?.(tr);
            return;
          }

          target
            .play()
            .then(() => {
              if (seq !== this.loadSeq) {
                target.pause();
                return;
              }
              if (target !== this.activeDeck()) {
                this.activeDeckIdx = this.activeDeckIdx === 0 ? 1 : 0;
              }
              this.activeTrackId = tr.id;
              this.currentTrackStartedAt = Date.now();
              this.pendingTrackId = null;
              this.preloadedTrackId = null;
              this.bufferingNext = false;
              if (nextActiveBlob) {
                this.prefetchedBlob = null;
                this.setActiveBlob(nextActiveBlob);
              } else {
                this.setActiveBlob(null);
              }
              this.unlocked = true;
              this.tuned = true;
              this.needsGesture = false;
              this.unbindAutoUnlock();
              this.cb.onTrackCommitted?.(tr);
              if (outgoing && outgoing !== target) {
                this.crossfade(outgoing, target, 350);
              } else {
                this.stopCrossfade(true);
                target.volume = this.effectiveVolume();
                this.preloadNext(this.pendingPreloadTrack ?? this.cb.getRadio().next_track);
              }
            })
            .catch((err) => {
              if (seq !== this.loadSeq) return;
              const name = err && typeof err === "object" ? (err as DOMException).name : "";
              this.pendingTrackId = null;
              this.bufferingNext = false;
              if (name === "AbortError") {
                console.warn(`audio play aborted for track #${tr.id}`, err);
                setTimeout(() => {
                  if (this.tuned && !this.needsGesture && this.cb.getRadio().track?.id === tr.id) {
                    this.sync(false);
                  }
                }, 400);
                return;
              }
              if (name === "NotAllowedError") {
                console.warn(`audio play blocked (NotAllowedError) for track #${tr.id}`);
                this.activeTrackId = tr.id;
                if (target !== this.activeDeck()) {
                  this.activeDeckIdx = this.activeDeckIdx === 0 ? 1 : 0;
                }
                this.needsGesture = true;
                this.bindAutoUnlock();
                this.cb.onTrackCommitted?.(tr);
              } else {
                retryOrFail(`play rejected (${name || "error"})`, err);
              }
            });
        };

        const onReady = () => tryPlay();
        const onMeta = () => {
          if (target.readyState >= 1) tryPlay();
        };
        const onErr = () => retryOrFail("media error", target.error);

        this.cleanupPending = cleanup;
        if (target.readyState >= 1 && !target.error) {
          tryPlay();
          return;
        }
        target.addEventListener("canplay", onReady, { once: true });
        target.addEventListener("loadedmetadata", onMeta, { once: true });
        target.addEventListener("error", onErr, { once: true });
        this.retryTimer = setTimeout(() => {
          if (target.readyState >= 1 && !target.error) {
            tryPlay();
          } else {
            retryOrFail("buffer timeout");
          }
        }, 12000);
      };

      startLoad(resolvedSrc, !reusePreloaded);
      return;
    }

    // Do NOT restart an already-ended track during the grace gap before the server advances to the next track.
    if (cur && cur.paused && !cur.ended && r.status === "play") {
      const seq = ++this.loadSeq;
      const resumePlay = () => {
        if (seq !== this.loadSeq || this.activeTrackId !== tr.id) return;
        const pos = this.serverTargetElapsed();
        if (
          pos > 0.25 &&
          Number.isFinite(cur.duration) &&
          pos < cur.duration - 0.5 &&
          Math.abs(cur.currentTime - pos) > 1.0
        ) {
          try {
            cur.currentTime = pos;
          } catch {
            /* ignore */
          }
        }
        cur.muted = false;
        cur.volume = this.effectiveVolume();
        cur
          .play()
          .then(() => {
            if (seq !== this.loadSeq || this.activeTrackId !== tr.id) return;
            this.needsGesture = false;
            this.unbindAutoUnlock();
            this.stopCrossfade(true);
            cur.volume = this.effectiveVolume();
            this.preloadNext(this.cb.getRadio().next_track);
          })
          .catch((err) => {
            if (seq !== this.loadSeq || this.activeTrackId !== tr.id) return;
            const name = err && typeof err === "object" ? (err as DOMException).name : "";
            if (name === "AbortError") return;
            if (name === "NotAllowedError") {
              console.warn(`audio resume blocked (NotAllowedError) for track #${tr.id}`);
              this.needsGesture = true;
              this.bindAutoUnlock();
            } else {
              console.warn("audio resume failed:", err);
              this.cb.onError("音频暂不可用");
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
      if (!this.fadeTimer && Math.abs(cur.volume - this.effectiveVolume()) > 0.01) {
        cur.volume = this.effectiveVolume();
      }
      const targetSec = this.serverTargetElapsed();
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

  destroy() {
    if (this.externalPauseTimer) {
      clearTimeout(this.externalPauseTimer);
      this.externalPauseTimer = null;
    }
    this.unbindAutoUnlock();
    this.clearPending();
    this.stopCrossfade(false);
    this.cancelPrefetch();
    this.revokePrefetchedBlob();
    this.setActiveBlob(null);
  }
}
