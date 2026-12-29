import type { RadioSnapshot, Track } from "./types";

const SILENT_WAV =
  "data:audio/wav;base64,UklGRigAAABXQVZFZm10IBIAAAABAAEARKwAAIhYAQACABAAAABkYXRhAgAAAAEA";

export interface AudioCallbacks {
  getRadio: () => RadioSnapshot;
  getServerOffsetMs: () => number;
  onError: (msg: string) => void;
  onTrackCommitted?: (track: Track) => void;
}

type BlobEntry = { trackId: number; url: string };

/**
 * First-principles audio engine for small (3-6 MB) immutable tracks behind high-RTT proxies.
 * Loads every track with a single `fetch -> Blob URL` request (eliminating browser 206 Range
 * probe waterfalls, 304 retry storms, and seek cancellations), while keeping at most two
 * Blob URLs alive (active + prefetched next). Falls back to direct URL only if fetch fails.
 */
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
  private unlocked = false;
  private unlockBound = false;
  private loadSeq = 0;
  private loadingTrackId: number | null = null;
  private failedTrackId: number | null = null;
  private activeBlob: BlobEntry | null = null;
  private nextBlob: BlobEntry | null = null;
  private activeAbort: AbortController | null = null;
  private prefetchAbort: AbortController | null = null;
  private prefetchingId: number | null = null;
  private nextTarget: Track | null = null;
  private trackStartedAt = 0;
  private fadeTimer: ReturnType<typeof setInterval> | null = null;
  private fadeOutgoing: HTMLAudioElement | null = null;
  private suppressPauseUntil = 0;
  private externalPauseTimer: ReturnType<typeof setTimeout> | null = null;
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

  activeDeck(): HTMLAudioElement | null {
    return this.activeDeckIdx === 0 ? this.deckA : this.deckB;
  }

  private spareDeck(): HTMLAudioElement | null {
    return this.activeDeckIdx === 0 ? this.deckB : this.deckA;
  }

  isAudiblyPlaying(): boolean {
    const cur = this.activeDeck();
    return Boolean(
      this.tuned && cur && !cur.paused && this.activeTrackId !== null && cur.readyState >= 2,
    );
  }

  effectiveVolume(): number {
    return this.muted ? 0 : Math.max(0, Math.min(1, this.volume));
  }

  setVolume(next: number) {
    this.volume = Math.max(0, Math.min(1, next));
    if (this.volume > 0 && this.muted) this.muted = false;
    try {
      localStorage.setItem("radio_volume", String(this.volume));
      localStorage.setItem("radio_muted", this.muted ? "1" : "0");
    } catch {
      /* ignore */
    }
    const cur = this.activeDeck();
    if (cur && !this.fadeTimer) cur.volume = this.effectiveVolume();
  }

  toggleMute() {
    this.muted = !this.muted;
    if (!this.muted && this.volume === 0) this.volume = 0.6;
    this.setVolume(this.volume);
  }

  serverTargetElapsed(): number {
    const r = this.cb.getRadio();
    if (r.status !== "play" || r.started_at_ms <= 0) return r.elapsed;
    const sec = (Date.now() + this.cb.getServerOffsetMs() - r.started_at_ms) / 1000;
    if (sec < 0) return 0;
    return r.duration > 0 ? Math.min(r.duration, sec) : sec;
  }

  private markInternalPause(ms = 350) {
    this.suppressPauseUntil = Math.max(this.suppressPauseUntil, Date.now() + ms);
    if (this.externalPauseTimer) {
      clearTimeout(this.externalPauseTimer);
      this.externalPauseTimer = null;
    }
  }

  private revokeEntry(entry: BlobEntry | null) {
    if (entry) URL.revokeObjectURL(entry.url);
  }

  private abortActiveLoad() {
    if (this.activeAbort) {
      this.activeAbort.abort();
      this.activeAbort = null;
    }
    this.loadingTrackId = null;
    this.bufferingNext = false;
  }

  private abortPrefetch() {
    if (this.prefetchAbort) {
      this.prefetchAbort.abort();
      this.prefetchAbort = null;
    }
    this.prefetchingId = null;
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

  // Unlock both <audio> elements inside the first user gesture so crossfades onto the spare deck
  // are never blocked on Safari/iOS/Firefox.
  unlockDecks() {
    if (this.unlocked) return;
    this.markInternalPause(400);
    for (const el of [this.deckA, this.deckB]) {
      if (!el || el.getAttribute("src")) continue;
      el.src = SILENT_WAV;
      el.muted = true;
      const pr = el.play();
      const reset = () => {
        if (el.src === SILENT_WAV) {
          el.pause();
          el.currentTime = 0;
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

  private stopCrossfade(resetOutgoing = true) {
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

  private crossfade(outgoing: HTMLAudioElement | null, incoming: HTMLAudioElement, ms = 350) {
    this.stopCrossfade(true);
    if (!outgoing || outgoing === incoming || outgoing.paused) {
      incoming.volume = this.effectiveVolume();
      return;
    }
    this.fadeOutgoing = outgoing;
    incoming.volume = 0;
    const start = Date.now();
    this.fadeTimer = setInterval(() => {
      const t = Math.min(1, (Date.now() - start) / ms);
      const gain = this.effectiveVolume();
      incoming.volume = t * gain;
      outgoing.volume = Math.max(0, (1 - t) * gain);
      if (t >= 1) {
        this.stopCrossfade(true);
      }
    }, 20);
  }

  private shouldPrefetch(elapsedSec: number, durationSec: number): boolean {
    if (this.trackStartedAt > 0 && Date.now() - this.trackStartedAt >= 15000) return true;
    if (elapsedSec >= 15) return true;
    return durationSec > 0 && durationSec - elapsedSec <= 30;
  }

  private startPrefetch(tr: Track) {
    if (!tr.audio_url || tr.id === this.activeTrackId || tr.id === this.loadingTrackId) return;
    if (this.nextBlob?.trackId === tr.id || this.prefetchingId === tr.id) return;

    this.abortPrefetch();
    this.revokeEntry(this.nextBlob);
    this.nextBlob = null;

    const ac = new AbortController();
    this.prefetchAbort = ac;
    this.prefetchingId = tr.id;
    const tid = tr.id;
    const url = tr.audio_url;

    void (async () => {
      try {
        const resp = await fetch(url, { credentials: "same-origin", signal: ac.signal });
        if (!resp.ok) return;
        const blob = await resp.blob();
        if (ac.signal.aborted || this.prefetchAbort !== ac) return;
        if (this.activeTrackId === tid || this.nextTarget?.id !== tid) return;
        this.nextBlob = { trackId: tid, url: URL.createObjectURL(blob) };
      } catch {
        /* ignore abort / transient error; active load retries directly */
      } finally {
        if (this.prefetchAbort === ac) {
          this.prefetchAbort = null;
          this.prefetchingId = null;
        }
      }
    })();
  }

  preloadNext(
    nextTr: Track | null | undefined,
    elapsedSec = this.serverTargetElapsed(),
    durationSec = this.cb.getRadio().duration,
  ) {
    this.nextTarget = nextTr ?? null;
    if (!nextTr?.audio_url || nextTr.id === this.activeTrackId) {
      this.abortPrefetch();
      this.revokeEntry(this.nextBlob);
      this.nextBlob = null;
      return;
    }
    if (this.prefetchingId !== null && this.prefetchingId !== nextTr.id) this.abortPrefetch();
    if (this.nextBlob && this.nextBlob.trackId !== nextTr.id) {
      this.revokeEntry(this.nextBlob);
      this.nextBlob = null;
    }
    if (this.shouldPrefetch(elapsedSec, durationSec)) this.startPrefetch(nextTr);
  }

  tickPreload(elapsedSec: number, durationSec: number) {
    if (!this.tuned || this.bufferingNext || this.fadeTimer) return;
    const nextTr = this.nextTarget ?? this.cb.getRadio().next_track ?? null;
    if (!nextTr?.audio_url || nextTr.id === this.activeTrackId) return;
    if (this.nextBlob?.trackId === nextTr.id || this.prefetchingId === nextTr.id) return;
    if (this.shouldPrefetch(elapsedSec, durationSec)) this.startPrefetch(nextTr);
  }

  pauseForExternal() {
    this.markInternalPause(400);
    this.loadSeq++;
    this.abortActiveLoad();
    this.stopCrossfade(true);
    const cur = this.activeDeck();
    if (cur && !cur.paused) cur.pause();
    this.tuned = false;
    this.needsGesture = true;
    this.bindAutoUnlock();
  }

  handleDeckPause(el: HTMLAudioElement) {
    if (el !== this.activeDeck() || el.ended) return;
    if (!this.tuned || this.needsGesture || this.fadeTimer || this.bufferingNext) return;
    if (Date.now() < this.suppressPauseUntil || this.cb.getRadio().status !== "play") return;
    if (this.externalPauseTimer) clearTimeout(this.externalPauseTimer);
    this.externalPauseTimer = setTimeout(() => {
      this.externalPauseTimer = null;
      if (el !== this.activeDeck() || !el.paused || el.ended) return;
      if (!this.tuned || this.needsGesture || this.fadeTimer || this.bufferingNext) return;
      if (Date.now() < this.suppressPauseUntil || this.cb.getRadio().status !== "play") return;
      this.pauseForExternal();
    }, 150);
  }

  setTuned(next: boolean) {
    if (!this.deckA && !this.deckB) return;
    if (!next) {
      this.markInternalPause(400);
      this.loadSeq++;
      this.abortActiveLoad();
      this.abortPrefetch();
      this.stopCrossfade(false);
      for (const el of [this.deckA, this.deckB]) {
        if (!el) continue;
        el.pause();
        el.currentTime = 0;
        el.playbackRate = 1.0;
      }
      this.revokeEntry(this.activeBlob);
      this.revokeEntry(this.nextBlob);
      this.activeBlob = null;
      this.nextBlob = null;
      this.activeTrackId = null;
      this.failedTrackId = null;
      this.nextTarget = null;
      this.trackStartedAt = 0;
      this.tuned = false;
      return;
    }
    this.markInternalPause(350);
    this.failedTrackId = null;
    this.needsGesture = false;
    this.tuned = true;
    const r = this.cb.getRadio();
    if (r.track?.audio_url && r.status === "play") this.sync(false);
  }

  reset() {
    this.markInternalPause(400);
    this.loadSeq++;
    this.abortActiveLoad();
    this.abortPrefetch();
    this.stopCrossfade(false);
    for (const el of [this.deckA, this.deckB]) {
      if (!el) continue;
      el.pause();
      el.currentTime = 0;
    }
    this.revokeEntry(this.activeBlob);
    this.revokeEntry(this.nextBlob);
    this.activeBlob = null;
    this.nextBlob = null;
    this.activeTrackId = null;
    this.nextTarget = null;
    this.trackStartedAt = 0;
  }

  private async playOnDeck(
    target: HTMLAudioElement,
    outgoing: HTMLAudioElement | null,
    tr: Track,
    blobEntry: BlobEntry | null,
    srcUrl: string,
    seq: number,
  ) {
    if (seq !== this.loadSeq) {
      if (blobEntry && blobEntry !== this.activeBlob && blobEntry !== this.nextBlob) {
        this.revokeEntry(blobEntry);
      }
      return;
    }

    this.markInternalPause(350);
    target.pause();
    target.src = srcUrl;
    target.preload = "auto";
    target.muted = false;
    target.playbackRate = 1.0;

    // Wait briefly for local Blob metadata so seeking to live offset is exact and 0ms.
    if (target.readyState < 1) {
      await new Promise<void>((resolve, reject) => {
        const timer = setTimeout(() => {
          cleanup();
          reject(new Error("metadata timeout"));
        }, 10000);
        const onMeta = () => {
          cleanup();
          resolve();
        };
        const onErr = () => {
          cleanup();
          reject(new Error("media error"));
        };
        const cleanup = () => {
          clearTimeout(timer);
          target.removeEventListener("loadedmetadata", onMeta);
          target.removeEventListener("error", onErr);
        };
        target.addEventListener("loadedmetadata", onMeta, { once: true });
        target.addEventListener("error", onErr, { once: true });
        target.load();
      });
    }

    if (seq !== this.loadSeq) return;

    const pos = this.serverTargetElapsed();
    // On a local Blob URL seeking is instant; on HTTP fallback skip tiny (<2s) seeks to avoid Range cancels.
    const seekThreshold = blobEntry ? 0.35 : 2.0;
    if (pos > seekThreshold && Number.isFinite(target.duration) && pos < target.duration - 0.5) {
      try {
        target.currentTime = pos;
      } catch {
        /* ignore */
      }
    }

    const hasActivation =
      typeof navigator !== "undefined" &&
      "userActivation" in navigator &&
      navigator.userActivation.hasBeenActive;
    if (!hasActivation && !this.unlocked) {
      this.promoteBlob(blobEntry);
      if (target !== this.activeDeck()) this.activeDeckIdx = this.activeDeckIdx === 0 ? 1 : 0;
      this.activeTrackId = tr.id;
      this.loadingTrackId = null;
      this.bufferingNext = false;
      this.needsGesture = true;
      this.bindAutoUnlock();
      this.cb.onTrackCommitted?.(tr);
      return;
    }

    await target.play();
    if (seq !== this.loadSeq) {
      this.markInternalPause(300);
      target.pause();
      return;
    }

    this.promoteBlob(blobEntry);
    if (target !== this.activeDeck()) this.activeDeckIdx = this.activeDeckIdx === 0 ? 1 : 0;
    this.activeTrackId = tr.id;
    this.trackStartedAt = Date.now();
    this.loadingTrackId = null;
    this.bufferingNext = false;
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
    }
    this.preloadNext(this.nextTarget ?? this.cb.getRadio().next_track);
  }

  private promoteBlob(next: BlobEntry | null) {
    if (this.activeBlob && this.activeBlob !== next) {
      this.revokeEntry(this.activeBlob);
    }
    this.activeBlob = next;
  }

  sync(forceReload = false) {
    if (!this.tuned || (!forceReload && this.needsGesture)) return;
    const r = this.cb.getRadio();
    const tr = r.track ?? null;
    const cur = this.activeDeck();
    if (!tr || !tr.audio_url || r.status === "stop") {
      this.markInternalPause(400);
      this.abortActiveLoad();
      this.stopCrossfade(true);
      cur?.pause();
      return;
    }
    if (r.status === "loading") return;

    const needLoad =
      this.activeTrackId !== tr.id ||
      (forceReload && this.loadingTrackId !== tr.id && !cur?.currentSrc) ||
      Boolean(cur?.error);

    if (needLoad) {
      if (!forceReload && (this.loadingTrackId === tr.id || this.failedTrackId === tr.id)) return;
      this.failedTrackId = null;
      this.abortActiveLoad();

      const outgoing = cur;
      const spare = this.spareDeck();
      const target = outgoing && !outgoing.paused && outgoing.readyState >= 2 && spare
        ? spare
        : (cur ?? spare);
      if (!target) return;

      const seq = ++this.loadSeq;
      this.loadingTrackId = tr.id;
      this.bufferingNext = true;

      // Consume prefetched Blob if ready; otherwise cancel any stale prefetch and fetch once.
      let readyBlob: BlobEntry | null = null;
      if (this.nextBlob?.trackId === tr.id) {
        readyBlob = this.nextBlob;
        this.nextBlob = null;
      } else {
        this.abortPrefetch();
      }

      const ac = new AbortController();
      this.activeAbort = ac;

      void (async () => {
        let blobEntry = readyBlob;
        let srcUrl = blobEntry?.url ?? "";
        try {
          if (!blobEntry) {
            const resp = await fetch(tr.audio_url!, {
              credentials: "same-origin",
              signal: ac.signal,
            });
            if (!resp.ok) throw new Error(`HTTP ${resp.status}`);
            const blob = await resp.blob();
            if (ac.signal.aborted || seq !== this.loadSeq) return;
            blobEntry = { trackId: tr.id, url: URL.createObjectURL(blob) };
            srcUrl = blobEntry.url;
          }
          await this.playOnDeck(target, outgoing, tr, blobEntry, srcUrl, seq);
        } catch (err) {
          if (ac.signal.aborted || seq !== this.loadSeq) {
            if (blobEntry && blobEntry !== this.activeBlob) this.revokeEntry(blobEntry);
            return;
          }
          const name = err && typeof err === "object" ? (err as DOMException).name : "";
          if (name === "NotAllowedError") {
            console.warn(`audio play blocked (NotAllowedError) for track #${tr.id}`);
            this.promoteBlob(blobEntry);
            if (target !== this.activeDeck()) this.activeDeckIdx = this.activeDeckIdx === 0 ? 1 : 0;
            this.activeTrackId = tr.id;
            this.loadingTrackId = null;
            this.bufferingNext = false;
            this.needsGesture = true;
            this.bindAutoUnlock();
            this.cb.onTrackCommitted?.(tr);
            return;
          }
          if (name === "AbortError") {
            console.warn(`audio aborted for track #${tr.id}`, err);
            this.loadingTrackId = null;
            this.bufferingNext = false;
            return;
          }
          // Single direct HTTP fallback if Blob fetch itself failed.
          if (!blobEntry && tr.audio_url) {
            console.warn(`blob fetch failed for track #${tr.id}, falling back to direct stream`, err);
            try {
              await this.playOnDeck(target, outgoing, tr, null, tr.audio_url, seq);
              return;
            } catch (fbErr) {
              console.warn(`fallback stream failed for track #${tr.id}`, fbErr);
            }
          }
          if (blobEntry && blobEntry !== this.activeBlob) this.revokeEntry(blobEntry);
          this.loadingTrackId = null;
          this.failedTrackId = tr.id;
          this.bufferingNext = false;
          this.cb.onTrackCommitted?.(tr);
          this.cb.onError("音频暂不可用");
        } finally {
          if (this.activeAbort === ac) this.activeAbort = null;
        }
      })();
      return;
    }

    // Resume an already-loaded active track (never restart an already-ended track during server grace gap).
    if (cur && cur.paused && !cur.ended && r.status === "play") {
      const pos = this.serverTargetElapsed();
      if (
        pos > 0.35 &&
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
      const seq = this.loadSeq;
      void cur.play().catch((err) => {
        if (seq !== this.loadSeq) return;
        const name = err && typeof err === "object" ? (err as DOMException).name : "";
        if (name === "NotAllowedError") {
          this.needsGesture = true;
          this.bindAutoUnlock();
        } else if (name !== "AbortError") {
          console.warn("audio resume failed:", err);
        }
      });
      return;
    }

    // Smooth drift correction while playing.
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
    this.abortActiveLoad();
    this.abortPrefetch();
    this.stopCrossfade(false);
    this.revokeEntry(this.activeBlob);
    this.revokeEntry(this.nextBlob);
    this.activeBlob = null;
    this.nextBlob = null;
  }
}
