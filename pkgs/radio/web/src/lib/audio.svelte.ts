import type { RadioSnapshot, Track } from "./types";

const SILENT_WAV =
  "data:audio/wav;base64,UklGRigAAABXQVZFZm10IBIAAAABAAEARKwAAIhYAQACABAAAABkYXRhAgAAAAEA";

export interface AudioCallbacks {
  getRadio: () => RadioSnapshot;
  getServerOffsetMs: () => number;
  onError: (msg: string) => void;
  onTrackCommitted?: (track: Track) => void;
}

type MSEConstructor = typeof MediaSource;

type DeckSession = {
  trackId: number;
  startOffsetSec: number;
  ms: MediaSource;
  msUrl: string;
  ac: AbortController;
  sb: SourceBuffer | null;
  started: boolean;
};

type DeckState =
  | { kind: "idle" }
  | { kind: "playing"; trackId: number; startedAtMs: number }
  | { kind: "blocked"; trackId: number; reason: "autoplay" | "external_pause" }
  | { kind: "failed"; trackId: number };

const IDLE_DECK: DeckState = { kind: "idle" };

function getMSE(): MSEConstructor | null {
  if (typeof window === "undefined") return null;
  const w = window as unknown as {
    ManagedMediaSource?: MSEConstructor;
    MediaSource?: MSEConstructor;
  };
  return w.ManagedMediaSource ?? w.MediaSource ?? null;
}

/**
 * Pure modern MSE (`ManagedMediaSource ?? MediaSource`) + `ReadableStream` audio engine.
 * - Streams lossless remuxed WebM/Opus or fMP4/AAC from `/api/stream/{id}?start=<sec>`.
 * - O(1) sliding-window SourceBuffer eviction (60s keep window) handles tracks of any length.
 * - Pre-opens the next track onto the spare deck during the final 30s for 0ms gapless handoff
 *   with zero splice clicks and zero double downloads.
 */
export class AudioEngine {
  deckA: HTMLAudioElement | null = null;
  deckB: HTMLAudioElement | null = null;

  private deck = $state<DeckState>(IDLE_DECK);
  private loadingTrackId = $state<number | null>(null);
  private sessions: [DeckSession | null, DeckSession | null] = [null, null];

  readonly tuned = $derived(this.deck.kind !== "blocked");
  readonly needsGesture = $derived(this.deck.kind === "blocked");
  readonly activeTrackId = $derived(
    this.deck.kind === "playing" || this.deck.kind === "blocked" ? this.deck.trackId : null,
  );
  readonly bufferingNext = $derived(this.loadingTrackId !== null);

  volume = $state(1);
  muted = $state(false);
  readonly volPct = $derived(Math.round((this.muted ? 0 : this.volume) * 100));

  private activeDeckIdx: 0 | 1 = 0;
  private unlocked = false;
  private unlockBound = false;
  private loadSeq = 0;
  private nextTarget: Track | null = null;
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

  private deckEl(idx: 0 | 1): HTMLAudioElement | null {
    return idx === 0 ? this.deckA : this.deckB;
  }

  private spareIdx(): 0 | 1 {
    return this.activeDeckIdx === 0 ? 1 : 0;
  }

  activeDeck(): HTMLAudioElement | null {
    return this.deckEl(this.activeDeckIdx);
  }

  currentElapsed(): number {
    const cur = this.activeDeck();
    const sess = this.sessions[this.activeDeckIdx];
    if (!cur || !sess || !Number.isFinite(cur.currentTime)) return this.serverTargetElapsed();
    return sess.startOffsetSec + cur.currentTime;
  }

  isAudiblyPlaying(): boolean {
    const cur = this.activeDeck();
    return Boolean(this.deck.kind === "playing" && cur && !cur.paused && cur.readyState >= 2);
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

  private teardownSession(idx: 0 | 1) {
    const sess = this.sessions[idx];
    if (!sess) return;
    this.sessions[idx] = null;
    sess.ac.abort();
    URL.revokeObjectURL(sess.msUrl);
    const el = this.deckEl(idx);
    if (el) {
      this.markInternalPause(350);
      el.pause();
    }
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

  unlockDecks() {
    if (this.unlocked) return;
    this.markInternalPause(400);
    for (const el of [this.deckA, this.deckB]) {
      if (!el) continue;
      // Required for ManagedMediaSource on iOS Safari 17.1+ to fire `sourceopen`.
      (el as HTMLAudioElement & { disableRemotePlayback?: boolean }).disableRemotePlayback = true;
      if (el.getAttribute("src")) continue;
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
      if (pr && typeof pr.then === "function") pr.then(reset).catch(reset);
      else el.muted = false;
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
      const outIdx: 0 | 1 = out === this.deckA ? 0 : 1;
      this.teardownSession(outIdx);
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
      if (t >= 1) this.stopCrossfade(true);
    }, 20);
  }

  private openStreamOnDeck(idx: 0 | 1, tr: Track, startOffsetSec: number): DeckSession | null {
    const el = this.deckEl(idx);
    const MSE = getMSE();
    if (!el || !tr.stream_url || !MSE) return null;

    const mime = tr.stream_mime || 'audio/webm; codecs="opus"';
    if (!MSE.isTypeSupported(mime)) {
      console.warn(`MSE unsupported mime: ${mime}`);
      return null;
    }

    this.teardownSession(idx);
    (el as HTMLAudioElement & { disableRemotePlayback?: boolean }).disableRemotePlayback = true;

    const ms = new MSE();
    const msUrl = URL.createObjectURL(ms as unknown as Blob);
    const ac = new AbortController();
    const sess: DeckSession = {
      trackId: tr.id,
      startOffsetSec,
      ms,
      msUrl,
      ac,
      sb: null,
      started: false,
    };
    this.sessions[idx] = sess;

    const url =
      startOffsetSec > 0
        ? `${tr.stream_url}?start=${startOffsetSec.toFixed(2)}`
        : tr.stream_url;

    const onSourceOpen = () => {
      if (this.sessions[idx] !== sess || sess.started || sess.ac.signal.aborted) return;
      sess.started = true;
      let sb: SourceBuffer;
      try {
        sb = ms.addSourceBuffer(mime);
        sess.sb = sb;
      } catch (err) {
        console.warn(`addSourceBuffer failed for ${mime}`, err);
        this.teardownSession(idx);
        return;
      }
      void this.pumpStream(idx, el, sess, sb, url);
    };

    ms.addEventListener("sourceopen", onSourceOpen, { once: true });
    this.markInternalPause(350);
    el.pause();
    el.src = msUrl;
    el.muted = false;
    el.playbackRate = 1.0;
    return sess;
  }

  private async pumpStream(
    idx: 0 | 1,
    el: HTMLAudioElement,
    sess: DeckSession,
    sb: SourceBuffer,
    url: string,
  ) {
    const queue: Uint8Array[] = [];
    let readDone = false;
    let pumping = false;

    const waitUpdateEnd = () =>
      new Promise<void>((resolve) => {
        if (!sb.updating) {
          resolve();
          return;
        }
        sb.addEventListener("updateend", () => resolve(), { once: true });
      });

    const flush = async () => {
      if (pumping) return;
      pumping = true;
      try {
        while (this.sessions[idx] === sess && !sess.ac.signal.aborted) {
          if (sess.ms.readyState !== "open") return;
          if (sb.updating) await waitUpdateEnd();
          if (this.sessions[idx] !== sess || sess.ac.signal.aborted) return;

          // Sliding-window eviction keeps memory strictly O(1) even on hour-long tracks.
          if (sb.buffered.length > 0 && el.currentTime - sb.buffered.start(0) > 60) {
            const cut = el.currentTime - 30;
            if (cut > sb.buffered.start(0) + 1) {
              try {
                sb.remove(sb.buffered.start(0), cut);
                await waitUpdateEnd();
              } catch {
                /* ignore */
              }
            }
          }

          const chunk = queue.shift();
          if (!chunk) break;
          try {
            sb.appendBuffer(chunk as unknown as BufferSource);
            await waitUpdateEnd();
          } catch (err) {
            const name = err && typeof err === "object" ? (err as DOMException).name : "";
            if (name === "QuotaExceededError" && sb.buffered.length > 0) {
              const cut = Math.max(sb.buffered.start(0), el.currentTime - 15);
              if (cut > sb.buffered.start(0)) {
                try {
                  sb.remove(sb.buffered.start(0), cut);
                  await waitUpdateEnd();
                  queue.unshift(chunk);
                  continue;
                } catch {
                  /* fall through */
                }
              }
            }
            console.warn(`SourceBuffer append failed for track #${sess.trackId}`, err);
            return;
          }
        }
        if (
          readDone &&
          queue.length === 0 &&
          this.sessions[idx] === sess &&
          sess.ms.readyState === "open" &&
          !sb.updating
        ) {
          try {
            sess.ms.endOfStream();
          } catch {
            /* ignore */
          }
        }
      } finally {
        pumping = false;
      }
    };

    try {
      const resp = await fetch(url, { credentials: "same-origin", signal: sess.ac.signal });
      if (!resp.ok || !resp.body) throw new Error(`HTTP ${resp.status}`);
      const reader = resp.body.getReader();
      while (true) {
        const { done, value } = await reader.read();
        if (this.sessions[idx] !== sess || sess.ac.signal.aborted) {
          void reader.cancel().catch(() => {});
          return;
        }
        if (done) {
          readDone = true;
          await flush();
          return;
        }
        if (value && value.byteLength > 0) {
          queue.push(value);
          // Backpressure: let SourceBuffer drain if too many chunks pile up in memory.
          if (queue.length >= 6) {
            await flush();
          } else {
            void flush();
          }
        }
      }
    } catch (err) {
      if (sess.ac.signal.aborted || this.sessions[idx] !== sess) return;
      console.warn(`stream fetch error for track #${sess.trackId}`, err);
      if (sess.ms.readyState === "open" && !sb.updating) {
        try {
          sess.ms.endOfStream("network");
        } catch {
          /* ignore */
        }
      }
    }
  }

  private waitPlayable(el: HTMLAudioElement, sess: DeckSession, idx: 0 | 1, seq: number): Promise<void> {
    if (el.readyState >= 2) return Promise.resolve();
    return new Promise<void>((resolve, reject) => {
      const timer = setTimeout(() => {
        cleanup();
        reject(new Error("stream buffer timeout"));
      }, 12000);
      const onReady = () => {
        if (el.readyState >= 1) {
          cleanup();
          resolve();
        }
      };
      const onErr = () => {
        cleanup();
        reject(el.error ?? new Error("media error"));
      };
      const onAbort = () => {
        cleanup();
        reject(new DOMException("aborted", "AbortError"));
      };
      const cleanup = () => {
        clearTimeout(timer);
        el.removeEventListener("canplay", onReady);
        el.removeEventListener("loadeddata", onReady);
        el.removeEventListener("error", onErr);
        sess.ac.signal.removeEventListener("abort", onAbort);
      };
      el.addEventListener("canplay", onReady);
      el.addEventListener("loadeddata", onReady);
      el.addEventListener("error", onErr, { once: true });
      sess.ac.signal.addEventListener("abort", onAbort, { once: true });
      if (seq !== this.loadSeq || this.sessions[idx] !== sess) onAbort();
    });
  }

  private shouldPreload(elapsedSec: number, durationSec: number): boolean {
    if (this.deck.kind !== "playing") return false;
    return durationSec > 0 ? durationSec - elapsedSec <= 30 : elapsedSec >= 15;
  }

  preloadNext(
    nextTr: Track | null | undefined,
    elapsedSec = this.currentElapsed(),
    durationSec = this.cb.getRadio().duration,
  ) {
    this.nextTarget = nextTr ?? null;
    const spIdx = this.spareIdx();
    const spSess = this.sessions[spIdx];
    if (!nextTr?.stream_url || nextTr.id === this.activeTrackId) {
      if (spSess && !this.fadeTimer) this.teardownSession(spIdx);
      return;
    }
    if (spSess && spSess.trackId !== nextTr.id && !this.fadeTimer) {
      this.teardownSession(spIdx);
    }
    if (this.fadeTimer || this.loadingTrackId !== null) return;
    if (this.sessions[spIdx]?.trackId === nextTr.id) return;
    if (this.shouldPreload(elapsedSec, durationSec)) {
      this.openStreamOnDeck(spIdx, nextTr, 0);
    }
  }

  tickPreload(elapsedSec: number, durationSec: number) {
    if (this.deck.kind !== "playing" || this.loadingTrackId !== null || this.fadeTimer) return;
    const nextTr = this.nextTarget ?? this.cb.getRadio().next_track ?? null;
    if (!nextTr?.stream_url || nextTr.id === this.activeTrackId) return;
    const spIdx = this.spareIdx();
    if (this.sessions[spIdx]?.trackId === nextTr.id) return;
    if (this.shouldPreload(elapsedSec, durationSec)) {
      this.openStreamOnDeck(spIdx, nextTr, 0);
    }
  }

  pauseForExternal() {
    this.markInternalPause(400);
    this.loadSeq++;
    this.loadingTrackId = null;
    this.stopCrossfade(true);
    const cur = this.activeDeck();
    if (cur && !cur.paused) cur.pause();
    const tid = this.activeTrackId ?? this.cb.getRadio().track?.id ?? 0;
    this.deck = tid > 0 ? { kind: "blocked", trackId: tid, reason: "external_pause" } : IDLE_DECK;
    this.bindAutoUnlock();
  }

  handleDeckPause(el: HTMLAudioElement) {
    if (el !== this.activeDeck() || el.ended) return;
    if (this.deck.kind !== "playing" || this.fadeTimer || this.loadingTrackId !== null) return;
    if (Date.now() < this.suppressPauseUntil || this.cb.getRadio().status !== "play") return;
    if (this.externalPauseTimer) clearTimeout(this.externalPauseTimer);
    this.externalPauseTimer = setTimeout(() => {
      this.externalPauseTimer = null;
      if (el !== this.activeDeck() || !el.paused || el.ended) return;
      if (this.deck.kind !== "playing" || this.fadeTimer || this.loadingTrackId !== null) return;
      if (Date.now() < this.suppressPauseUntil || this.cb.getRadio().status !== "play") return;
      this.pauseForExternal();
    }, 150);
  }

  setTuned(next: boolean) {
    if (!this.deckA && !this.deckB) return;
    if (!next) {
      this.markInternalPause(400);
      this.loadSeq++;
      this.loadingTrackId = null;
      this.stopCrossfade(false);
      this.teardownSession(0);
      this.teardownSession(1);
      this.deck = IDLE_DECK;
      this.nextTarget = null;
      return;
    }
    this.markInternalPause(350);
    if (this.deck.kind === "blocked") {
      this.deck = { kind: "playing", trackId: this.deck.trackId, startedAtMs: Date.now() };
    } else if (this.deck.kind === "failed") {
      this.deck = IDLE_DECK;
    }
    const r = this.cb.getRadio();
    if (r.track?.stream_url && r.status === "play") this.sync(false);
  }

  reset() {
    this.markInternalPause(400);
    this.loadSeq++;
    this.loadingTrackId = null;
    this.stopCrossfade(false);
    this.teardownSession(0);
    this.teardownSession(1);
    this.deck = IDLE_DECK;
    this.nextTarget = null;
  }

  sync(forceReload = false) {
    if (!forceReload && this.deck.kind === "blocked") return;
    const r = this.cb.getRadio();
    const tr = r.track ?? null;
    const curIdx = this.activeDeckIdx;
    const cur = this.deckEl(curIdx);
    const curSess = this.sessions[curIdx];

    if (!tr || !tr.stream_url || r.status === "stop") {
      this.markInternalPause(400);
      this.loadingTrackId = null;
      this.stopCrossfade(true);
      cur?.pause();
      return;
    }
    if (r.status === "loading") return;

    const needLoad =
      this.activeTrackId !== tr.id ||
      curSess?.trackId !== tr.id ||
      (forceReload && !cur?.currentSrc) ||
      Boolean(cur?.error);

    if (needLoad) {
      const alreadyLoading = this.loadingTrackId === tr.id;
      const alreadyFailed = this.deck.kind === "failed" && this.deck.trackId === tr.id;
      if (!forceReload && (alreadyLoading || alreadyFailed)) return;

      const spIdx = this.spareIdx();
      const spSess = this.sessions[spIdx];
      const reuseSpare = Boolean(spSess && spSess.trackId === tr.id && !spSess.ac.signal.aborted);
      const targetIdx: 0 | 1 = reuseSpare
        ? spIdx
        : cur && !cur.paused && cur.readyState >= 2
          ? spIdx
          : curIdx;
      const target = this.deckEl(targetIdx);
      const outgoing = targetIdx === curIdx ? null : cur;
      if (!target) return;

      const seq = ++this.loadSeq;
      this.loadingTrackId = tr.id;

      let sess = reuseSpare ? spSess : null;
      if (!sess) {
        const pos = this.serverTargetElapsed();
        const startOffset = pos >= 2.0 && (tr.duration ?? 0) > pos + 1 ? Math.floor(pos) : 0;
        sess = this.openStreamOnDeck(targetIdx, tr, startOffset);
      }
      if (!sess) {
        this.loadingTrackId = null;
        this.deck = { kind: "failed", trackId: tr.id };
        this.cb.onTrackCommitted?.(tr);
        this.cb.onError("浏览器不支持 MSE 流式播放");
        return;
      }

      const activeSess = sess;
      void (async () => {
        try {
          await this.waitPlayable(target, activeSess, targetIdx, seq);
          if (seq !== this.loadSeq || this.sessions[targetIdx] !== activeSess) return;

          const hasActivation =
            typeof navigator !== "undefined" &&
            "userActivation" in navigator &&
            navigator.userActivation.hasBeenActive;
          if (!hasActivation && !this.unlocked) {
            this.activeDeckIdx = targetIdx;
            this.loadingTrackId = null;
            this.deck = { kind: "blocked", trackId: tr.id, reason: "autoplay" };
            this.bindAutoUnlock();
            this.cb.onTrackCommitted?.(tr);
            return;
          }

          await target.play();
          if (seq !== this.loadSeq || this.sessions[targetIdx] !== activeSess) {
            this.markInternalPause(300);
            target.pause();
            return;
          }

          this.activeDeckIdx = targetIdx;
          this.loadingTrackId = null;
          this.deck = { kind: "playing", trackId: tr.id, startedAtMs: Date.now() };
          this.unlocked = true;
          this.unbindAutoUnlock();
          this.cb.onTrackCommitted?.(tr);

          if (outgoing && outgoing !== target) {
            this.crossfade(outgoing, target, 350);
          } else {
            this.stopCrossfade(true);
            target.volume = this.effectiveVolume();
          }
          this.preloadNext(this.nextTarget ?? this.cb.getRadio().next_track);
        } catch (err) {
          if (seq !== this.loadSeq) return;
          const name = err && typeof err === "object" ? (err as DOMException).name : "";
          this.loadingTrackId = null;
          if (name === "NotAllowedError") {
            console.warn(`MSE play blocked (NotAllowedError) for track #${tr.id}`);
            this.activeDeckIdx = targetIdx;
            this.deck = { kind: "blocked", trackId: tr.id, reason: "autoplay" };
            this.bindAutoUnlock();
            this.cb.onTrackCommitted?.(tr);
            return;
          }
          if (name === "AbortError") {
            console.warn(`MSE play aborted for track #${tr.id}`, err);
            return;
          }
          console.warn(`MSE stream failed for track #${tr.id}`, err);
          this.teardownSession(targetIdx);
          this.deck = { kind: "failed", trackId: tr.id };
          this.cb.onTrackCommitted?.(tr);
          this.cb.onError("音频暂不可用");
        }
      })();
      return;
    }

    if (cur && cur.paused && !cur.ended && r.status === "play") {
      cur.muted = false;
      cur.volume = this.effectiveVolume();
      const seq = this.loadSeq;
      void cur.play().catch((err) => {
        if (seq !== this.loadSeq) return;
        const name = err && typeof err === "object" ? (err as DOMException).name : "";
        if (name === "NotAllowedError") {
          this.deck = { kind: "blocked", trackId: tr.id, reason: "autoplay" };
          this.bindAutoUnlock();
        } else if (name !== "AbortError") {
          console.warn("MSE resume failed:", err);
        }
      });
      return;
    }

    if (cur && !cur.paused && cur.readyState >= 2 && curSess) {
      if (!this.fadeTimer && Math.abs(cur.volume - this.effectiveVolume()) > 0.01) {
        cur.volume = this.effectiveVolume();
      }
      const targetSec = this.serverTargetElapsed();
      const actualSec = curSess.startOffsetSec + cur.currentTime;
      const drift = targetSec - actualSec;
      const absDrift = Math.abs(drift);
      if (absDrift >= 3.0) {
        // Re-open server-seeked stream through the single unified sync path when heavily out of sync.
        this.teardownSession(curIdx);
        this.deck = IDLE_DECK;
        this.loadingTrackId = null;
        this.sync(true);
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
    this.loadingTrackId = null;
    this.stopCrossfade(false);
    this.teardownSession(0);
    this.teardownSession(1);
    this.deck = IDLE_DECK;
  }
}
