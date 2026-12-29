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

type HeadEntry = {
  url: string;
  bytes: Uint8Array;
  complete: boolean;
};

type DeckSession = {
  trackId: number;
  startOffsetSec: number;
  ms: MediaSource;
  msUrl: string;
  ac: AbortController;
  sb: SourceBuffer | null;
  started: boolean;
  streamDone: boolean;
};

const HEAD_BYTES = 256 * 1024;
const MAX_HEAD_CACHE = 4;
const FADE_CURVE_POINTS = 64;
const FADE_IN_CURVE = Float32Array.from({ length: FADE_CURVE_POINTS }, (_, i) =>
  Math.sin((i / (FADE_CURVE_POINTS - 1)) * (Math.PI / 2)),
);
const FADE_OUT_CURVE = Float32Array.from({ length: FADE_CURVE_POINTS }, (_, i) =>
  Math.cos((i / (FADE_CURVE_POINTS - 1)) * (Math.PI / 2)),
);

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
  private failedTrackId = $state<number | null>(null);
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
  private prevTarget: Track | null = null;
  private headCache = new Map<number, HeadEntry>();
  private headInflight = new Map<number, AbortController>();
  private fadeTimer: ReturnType<typeof setInterval> | null = null;
  private fadeTimeout: ReturnType<typeof setTimeout> | null = null;
  private fadeOutgoing: HTMLAudioElement | null = null;
  private audioCtx: AudioContext | null = null;
  private masterGain: GainNode | null = null;
  private deckGains: [GainNode | null, GainNode | null] = [null, null];
  private trackGainByIdx: [number, number] = [1, 1];
  private suppressPauseUntil = 0;
  private lastDriftSeekAt = 0;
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
    let lat = 0;
    const ctx = this.audioCtx as (AudioContext & { outputLatency?: number }) | null;
    if (ctx && typeof ctx.outputLatency === "number" && ctx.outputLatency > 0 && ctx.outputLatency < 0.5) {
      lat = ctx.outputLatency;
    }
    return Math.max(0, sess.startOffsetSec + cur.currentTime - lat);
  }

  isAudiblyPlaying(): boolean {
    const cur = this.activeDeck();
    return Boolean(this.deck.kind === "playing" && cur && !cur.paused && cur.readyState >= 2);
  }

  effectiveVolume(): number {
    return this.muted ? 0 : Math.max(0, Math.min(1, this.volume));
  }

  private gainLinear(tr: Track | null | undefined): number {
    const db = tr?.gain_db;
    if (typeof db !== "number" || !Number.isFinite(db) || db >= 0) return 1;
    // Strictly downward-only attenuation (never boost > 0 dB).
    return Math.min(1, Math.max(0.05, Math.pow(10, db / 20)));
  }

  private ensureAudioGraph() {
    if (typeof window === "undefined" || this.audioCtx) return;
    if (!this.deckA || !this.deckB) return;
    const AC =
      window.AudioContext ??
      (window as unknown as { webkitAudioContext?: typeof AudioContext }).webkitAudioContext;
    if (!AC) return;
    try {
      const ctx = new AC();
      const master = ctx.createGain();
      master.gain.value = this.effectiveVolume();
      master.connect(ctx.destination);

      const gA = ctx.createGain();
      const gB = ctx.createGain();
      gA.gain.value = this.trackGainByIdx[0];
      gB.gain.value = this.trackGainByIdx[1];
      gA.connect(master);
      gB.connect(master);

      ctx.createMediaElementSource(this.deckA).connect(gA);
      ctx.createMediaElementSource(this.deckB).connect(gB);

      this.deckA.volume = 1;
      this.deckB.volume = 1;
      this.audioCtx = ctx;
      this.masterGain = master;
      this.deckGains = [gA, gB];
    } catch (err) {
      console.warn("Web Audio GainNode unavailable, falling back to element volume", err);
    }
  }

  private resumeAudioCtx() {
    if (this.audioCtx && this.audioCtx.state !== "running" && this.audioCtx.state !== "closed") {
      void this.audioCtx.resume().catch(() => {});
    }
  }

  private applyDeckGain(idx: 0 | 1, linear: number, rampSec = 0) {
    this.trackGainByIdx[idx] = linear;
    const g = this.deckGains[idx];
    const ctx = this.audioCtx;
    if (g && ctx) {
      const now = ctx.currentTime;
      g.gain.cancelScheduledValues(now);
      if (rampSec > 0) {
        g.gain.setValueAtTime(g.gain.value, now);
        g.gain.linearRampToValueAtTime(linear, now + rampSec);
      } else {
        g.gain.setValueAtTime(linear, now);
      }
      return;
    }
    const el = this.deckEl(idx);
    if (el && !this.fadeTimer) el.volume = this.effectiveVolume() * linear;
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
    if (this.masterGain && this.audioCtx) {
      this.masterGain.gain.setTargetAtTime(this.effectiveVolume(), this.audioCtx.currentTime, 0.015);
      return;
    }
    const cur = this.activeDeck();
    if (cur && !this.fadeTimer) cur.volume = this.effectiveVolume() * this.trackGainByIdx[this.activeDeckIdx];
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
    this.ensureAudioGraph();
    this.resumeAudioCtx();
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

  private isFading(): boolean {
    return this.fadeTimer !== null || this.fadeTimeout !== null;
  }

  private stopCrossfade(resetOutgoing = true) {
    if (this.fadeTimer) {
      clearInterval(this.fadeTimer);
      this.fadeTimer = null;
    }
    if (this.fadeTimeout) {
      clearTimeout(this.fadeTimeout);
      this.fadeTimeout = null;
    }
    const out = this.fadeOutgoing;
    this.fadeOutgoing = null;
    if (resetOutgoing && out && out !== this.activeDeck()) {
      const outIdx: 0 | 1 = out === this.deckA ? 0 : 1;
      this.teardownSession(outIdx);
      this.applyDeckGain(outIdx, 1);
    }
    const curIdx = this.activeDeckIdx;
    this.applyDeckGain(curIdx, this.trackGainByIdx[curIdx]);
  }

  private crossfade(outgoing: HTMLAudioElement | null, incoming: HTMLAudioElement, ms = 350) {
    this.stopCrossfade(true);
    const inIdx: 0 | 1 = incoming === this.deckA ? 0 : 1;
    const inTarget = this.trackGainByIdx[inIdx];
    if (!outgoing || outgoing === incoming || outgoing.paused) {
      this.applyDeckGain(inIdx, inTarget);
      return;
    }
    this.fadeOutgoing = outgoing;
    const outIdx: 0 | 1 = outgoing === this.deckA ? 0 : 1;
    const outGain = this.deckGains[outIdx];
    const inGain = this.deckGains[inIdx];
    const ctx = this.audioCtx;
    if (outGain && inGain && ctx) {
      // Sample-accurate equal-power crossfade (cos/sin) preserving each track's loudness gain
      // with no -3 dB midpoint dip.
      const now = ctx.currentTime;
      const dur = ms / 1000;
      const outStart = Math.max(0, outGain.gain.value);
      const outCurve = FADE_OUT_CURVE.map((v) => v * outStart);
      const inCurve = FADE_IN_CURVE.map((v) => v * inTarget);
      outGain.gain.cancelScheduledValues(now);
      outGain.gain.setValueCurveAtTime(outCurve, now, dur);

      inGain.gain.cancelScheduledValues(now);
      inGain.gain.setValueCurveAtTime(inCurve, now, dur);

      this.fadeTimeout = setTimeout(() => this.stopCrossfade(true), ms + 30);
      return;
    }
    incoming.volume = 0;
    const start = Date.now();
    this.fadeTimer = setInterval(() => {
      const t = Math.min(1, (Date.now() - start) / ms);
      const gain = this.effectiveVolume();
      incoming.volume = t * gain * inTarget;
      outgoing.volume = Math.max(0, (1 - t) * gain * this.trackGainByIdx[outIdx]);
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

    if (this.fadeOutgoing === el) {
      // Cancel any pending crossfade timer before reusing this deck so it cannot kill the new stream.
      this.stopCrossfade(false);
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
      streamDone: false,
    };
    this.sessions[idx] = sess;

    const url =
      startOffsetSec > 0
        ? `${tr.stream_url}${tr.stream_url.includes("?") ? "&" : "?"}start=${startOffsetSec.toFixed(2)}`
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

  private setHeadCache(trackId: number, entry: HeadEntry) {
    this.headCache.delete(trackId);
    this.headCache.set(trackId, entry);
    while (this.headCache.size > MAX_HEAD_CACHE) {
      const oldest = this.headCache.keys().next().value;
      if (oldest === undefined) break;
      this.headCache.delete(oldest);
    }
  }

  private cancelStaleHeads(keepIds: Set<number>) {
    for (const [id, ac] of this.headInflight) {
      if (!keepIds.has(id)) {
        ac.abort();
        this.headInflight.delete(id);
      }
    }
  }

  private prefetchHead(tr: Track | null | undefined) {
    if (!tr?.stream_url) return;
    if (this.deck.kind !== "playing" || this.loadingTrackId !== null) return;
    const cached = this.headCache.get(tr.id);
    if (cached && cached.url === tr.stream_url) return;
    if (this.headInflight.has(tr.id)) return;

    const url = tr.stream_url;
    const ac = new AbortController();
    this.headInflight.set(tr.id, ac);
    void (async () => {
      try {
        const resp = await fetch(url, {
          credentials: "same-origin",
          signal: ac.signal,
          headers: { Range: `bytes=0-${HEAD_BYTES - 1}` },
        });
        if (resp.status !== 206) {
          void resp.body?.cancel().catch(() => {});
          return;
        }
        const cr = resp.headers.get("Content-Range") ?? "";
        const m = cr.match(/^bytes\s+0-\d+\/(\d+)$/i);
        const total = m ? Number(m[1]) : NaN;
        const buf = await resp.arrayBuffer();
        if (ac.signal.aborted || buf.byteLength === 0) return;
        const bytes = new Uint8Array(buf);
        const complete = Number.isFinite(total) && bytes.byteLength >= total;
        this.setHeadCache(tr.id, { url, bytes, complete });
      } catch {
        /* ignore transient prefetch errors */
      } finally {
        if (this.headInflight.get(tr.id) === ac) {
          this.headInflight.delete(tr.id);
        }
      }
    })();
  }

  private scheduleHeadPrefetch() {
    if (this.deck.kind !== "playing" || this.loadingTrackId !== null) return;
    const nextTr = this.nextTarget ?? this.cb.getRadio().next_track ?? null;
    const prevTr = this.prevTarget ?? null;
    const keep = new Set<number>();
    if (nextTr?.id && nextTr.id !== this.activeTrackId) keep.add(nextTr.id);
    if (prevTr?.id && prevTr.id !== this.activeTrackId) keep.add(prevTr.id);
    this.cancelStaleHeads(keep);
    if (nextTr && keep.has(nextTr.id)) this.prefetchHead(nextTr);
    if (prevTr && keep.has(prevTr.id)) this.prefetchHead(prevTr);
  }

  private async pumpStream(
    idx: 0 | 1,
    el: HTMLAudioElement,
    sess: DeckSession,
    sb: SourceBuffer,
    url: string,
  ) {
    const KEEP_BUFFER_BACK_SEC = 30;
    const isActive = () => this.sessions[idx] === sess && !sess.ac.signal.aborted;
    const finishStream = () => {
      sess.streamDone = true;
      if (idx === this.activeDeckIdx) this.scheduleHeadPrefetch();
    };

    const waitUpdateEnd = () =>
      new Promise<void>((resolve) => {
        if (!sb.updating || !isActive()) {
          resolve();
          return;
        }
        const done = () => {
          sb.removeEventListener("updateend", done);
          sess.ac.signal.removeEventListener("abort", done);
          resolve();
        };
        sb.addEventListener("updateend", done, { once: true });
        sess.ac.signal.addEventListener("abort", done, { once: true });
      });

    const waitForSpace = (ms = 500) =>
      new Promise<void>((resolve) => {
        if (!isActive()) {
          resolve();
          return;
        }
        const done = () => {
          clearTimeout(timer);
          el.removeEventListener("timeupdate", done);
          sess.ac.signal.removeEventListener("abort", done);
          resolve();
        };
        const timer = setTimeout(done, ms);
        el.addEventListener("timeupdate", done, { once: true });
        sess.ac.signal.addEventListener("abort", done, { once: true });
      });

    const evictBehind = async (keepSec: number) => {
      if (sb.buffered.length === 0 || sess.ms.readyState !== "open") return;
      if (sb.updating) await waitUpdateEnd();
      if (!isActive() || sb.buffered.length === 0) return;
      const start = sb.buffered.start(0);
      const cut = el.currentTime - keepSec;
      if (cut > start + 2) {
        try {
          sb.remove(start, cut);
          await waitUpdateEnd();
        } catch {
          /* ignore */
        }
      }
    };

    const appendChunk = async (chunk: Uint8Array): Promise<boolean> => {
      while (isActive()) {
        if (sess.ms.readyState !== "open") return false;
        if (sb.updating) await waitUpdateEnd();
        if (!isActive() || sess.ms.readyState !== "open") return false;

        await evictBehind(KEEP_BUFFER_BACK_SEC);
        if (!isActive() || sess.ms.readyState !== "open") return false;

        try {
          sb.appendBuffer(chunk as unknown as BufferSource);
          await waitUpdateEnd();
          return true;
        } catch (err) {
          const name = err && typeof err === "object" ? (err as DOMException).name : "";
          if (name === "QuotaExceededError") {
            // Apply backpressure only when the browser's SourceBuffer quota is actually hit.
            await evictBehind(10);
            if (!isActive()) return false;
            await waitForSpace(500);
            continue;
          }
          if (!isActive()) return false;
          console.warn(`SourceBuffer append failed for track #${sess.trackId}`, err);
          if (sess.ms.readyState === "open" && !sb.updating) {
            try {
              sess.ms.endOfStream("decode");
            } catch {
              /* ignore */
            }
          }
          return false;
        }
      }
      return false;
    };

    const shouldCaptureHead =
      sess.startOffsetSec === 0 && this.headCache.get(sess.trackId)?.url !== url;
    const headParts: Uint8Array[] = [];
    let headLen = 0;
    let headSaved = !shouldCaptureHead;
    const saveHead = (complete: boolean) => {
      if (headSaved || headLen === 0) return;
      headSaved = true;
      const out = new Uint8Array(Math.min(headLen, HEAD_BYTES));
      let off = 0;
      for (const p of headParts) {
        const take = Math.min(p.byteLength, out.byteLength - off);
        if (take <= 0) break;
        out.set(p.subarray(0, take), off);
        off += take;
      }
      headParts.length = 0;
      this.setHeadCache(sess.trackId, { url, bytes: out, complete });
    };

    try {
      const cachedHead =
        sess.startOffsetSec === 0 ? this.headCache.get(sess.trackId) : undefined;
      const useHead = cachedHead && cachedHead.url === url ? cachedHead : null;
      let resumeFrom = 0;
      if (useHead) {
        // Refresh LRU position so prev/current stay warm for zero-cost restart/back skips.
        this.setHeadCache(sess.trackId, useHead);
        const ok = await appendChunk(useHead.bytes);
        if (!ok || !isActive()) return;
        if (useHead.complete) {
          if (sb.updating) await waitUpdateEnd();
          if (isActive() && sess.ms.readyState === "open" && !sb.updating) {
            try {
              sess.ms.endOfStream();
            } catch {
              /* ignore */
            }
          }
          finishStream();
          return;
        }
        resumeFrom = useHead.bytes.byteLength;
      }

      const resp = await fetch(url, {
        credentials: "same-origin",
        signal: sess.ac.signal,
        headers: resumeFrom > 0 ? { Range: `bytes=${resumeFrom}-` } : undefined,
      });
      if (resumeFrom > 0 && resp.status === 416) {
        if (sb.updating) await waitUpdateEnd();
        if (isActive() && sess.ms.readyState === "open" && !sb.updating) {
          try {
            sess.ms.endOfStream();
          } catch {
            /* ignore */
          }
        }
        finishStream();
        return;
      }
      if (resumeFrom > 0 && resp.status !== 206) {
        throw new Error(`Expected 206 for Range resume, got HTTP ${resp.status}`);
      }
      if (!resp.ok || !resp.body) throw new Error(`HTTP ${resp.status}`);

      const reader = resp.body.getReader();
      while (isActive()) {
        const { done, value } = await reader.read();
        if (!isActive()) {
          void reader.cancel().catch(() => {});
          return;
        }
        if (done) {
          saveHead(true);
          if (sb.updating) await waitUpdateEnd();
          if (isActive() && sess.ms.readyState === "open" && !sb.updating) {
            try {
              sess.ms.endOfStream();
            } catch {
              /* ignore */
            }
          }
          finishStream();
          return;
        }
        if (value && value.byteLength > 0) {
          if (!headSaved) {
            headParts.push(value);
            headLen += value.byteLength;
            if (headLen >= HEAD_BYTES) saveHead(false);
          }
          const ok = await appendChunk(value);
          if (!ok) {
            void reader.cancel().catch(() => {});
            return;
          }
        }
      }
      void reader.cancel().catch(() => {});
    } catch (err) {
      if (!isActive()) return;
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
        if (el.readyState >= 2) {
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
    prevTr: Track | null | undefined = this.prevTarget,
  ) {
    this.nextTarget = nextTr ?? null;
    this.prevTarget = prevTr ?? null;
    // Never touch the spare deck while a crossfade or track-switch load is using it.
    if (this.isFading() || this.loadingTrackId !== null) return;
    if (this.sessions[this.activeDeckIdx]?.streamDone) {
      this.scheduleHeadPrefetch();
    }
    const spIdx = this.spareIdx();
    const spSess = this.sessions[spIdx];
    if (!nextTr?.stream_url || nextTr.id === this.activeTrackId) {
      if (spSess) this.teardownSession(spIdx);
      return;
    }
    if (spSess && spSess.trackId !== nextTr.id) {
      this.teardownSession(spIdx);
    }
    if (this.sessions[spIdx]?.trackId === nextTr.id) return;
    if (this.shouldPreload(elapsedSec, durationSec)) {
      this.openStreamOnDeck(spIdx, nextTr, 0);
    }
  }

  tickPreload(elapsedSec: number, durationSec: number) {
    if (this.deck.kind !== "playing" || this.loadingTrackId !== null || this.isFading()) return;
    if (this.sessions[this.activeDeckIdx]?.streamDone || elapsedSec >= 4) {
      this.scheduleHeadPrefetch();
    }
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
    if (this.deck.kind !== "playing" || this.isFading() || this.loadingTrackId !== null) return;
    if (Date.now() < this.suppressPauseUntil || this.cb.getRadio().status !== "play") return;
    if (this.externalPauseTimer) clearTimeout(this.externalPauseTimer);
    this.externalPauseTimer = setTimeout(() => {
      this.externalPauseTimer = null;
      if (el !== this.activeDeck() || !el.paused || el.ended) return;
      if (this.deck.kind !== "playing" || this.isFading() || this.loadingTrackId !== null) return;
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
    this.failedTrackId = null;
    if (this.deck.kind === "blocked") {
      const curSess = this.sessions[this.activeDeckIdx];
      this.deck =
        curSess && curSess.trackId === this.deck.trackId
          ? { kind: "playing", trackId: this.deck.trackId, startedAtMs: Date.now() }
          : IDLE_DECK;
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
    this.failedTrackId = null;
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
      const alreadyFailed =
        this.failedTrackId === tr.id ||
        (this.deck.kind === "failed" && this.deck.trackId === tr.id);
      if (!forceReload && (alreadyLoading || alreadyFailed)) return;
      if (forceReload) this.failedTrackId = null;

      // Defer opening the live `?start=` stream until user activation exists so fresh page loads
      // never download megabytes of an outdated timestamp before autoplay is unlocked.
      const hasActivation =
        typeof navigator !== "undefined" &&
        "userActivation" in navigator &&
        navigator.userActivation.hasBeenActive;
      if (!hasActivation && !this.unlocked) {
        this.loadingTrackId = null;
        this.failedTrackId = null;
        this.deck = { kind: "blocked", trackId: tr.id, reason: "autoplay" };
        this.bindAutoUnlock();
        this.cb.onTrackCommitted?.(tr);
        return;
      }

      const spIdx = this.spareIdx();
      const spEl = this.deckEl(spIdx);
      const spSess = this.sessions[spIdx];
      const reuseSpare = Boolean(
        spSess &&
          spSess.trackId === tr.id &&
          !spSess.ac.signal.aborted &&
          spSess.ms.readyState !== "closed" &&
          !spEl?.error,
      );
      const targetIdx: 0 | 1 = reuseSpare
        ? spIdx
        : cur && !cur.paused && cur.readyState >= 2
          ? spIdx
          : curIdx;
      const target = this.deckEl(targetIdx);
      const outgoing = targetIdx === curIdx ? null : cur;
      const outgoingPlaying = Boolean(
        outgoing && outgoing !== target && !outgoing.paused && !outgoing.ended && outgoing.readyState >= 2,
      );
      if (!target) return;

      const seq = ++this.loadSeq;
      this.loadingTrackId = tr.id;

      let sess = reuseSpare ? spSess : null;
      if (!sess) {
        const pos = this.serverTargetElapsed();
        // Keep sub-second precision so unlocking mid-track doesn't jump lyrics/progress backward.
        const startOffset =
          pos >= 2.0 && (tr.duration ?? 0) > pos + 1 ? Math.round(pos * 10) / 10 : 0;
        sess = this.openStreamOnDeck(targetIdx, tr, startOffset);
      }
      if (!sess) {
        this.loadingTrackId = null;
        this.failedTrackId = tr.id;
        if (!outgoingPlaying) {
          this.deck = { kind: "failed", trackId: tr.id };
          this.cb.onTrackCommitted?.(tr);
        }
        this.cb.onError("浏览器不支持 MSE 流式播放");
        return;
      }

      const activeSess = sess;
      void (async () => {
        try {
          await this.waitPlayable(target, activeSess, targetIdx, seq);
          if (seq !== this.loadSeq || this.sessions[targetIdx] !== activeSess) return;

          // Live mid-track join: compensate for fetch/decode latency inside the already-buffered
          // stream so audio, lyrics, and progress start at the true live server timestamp
          // without snapping backward to the stale `?start=` request time.
          if (activeSess.startOffsetSec > 0) {
            const deadline = Date.now() + 500;
            while (
              Date.now() < deadline &&
              seq === this.loadSeq &&
              this.sessions[targetIdx] === activeSess
            ) {
              const targetDelta = this.serverTargetElapsed() - activeSess.startOffsetSec;
              const bufEnd =
                target.buffered.length > 0
                  ? target.buffered.end(target.buffered.length - 1)
                  : 0;
              if (bufEnd >= targetDelta + 0.25 || activeSess.streamDone) break;
              await new Promise((r) => setTimeout(r, 25));
            }
            if (seq !== this.loadSeq || this.sessions[targetIdx] !== activeSess) return;
            if (target.buffered.length > 0) {
              const delta = this.serverTargetElapsed() - activeSess.startOffsetSec;
              const maxSeek = target.buffered.end(target.buffered.length - 1) - 0.15;
              if (delta > 0.08 && maxSeek > 0.08) {
                target.currentTime = Math.min(delta, maxSeek);
              }
            }
          }

          await target.play();
          if (seq !== this.loadSeq || this.sessions[targetIdx] !== activeSess) {
            this.markInternalPause(300);
            target.pause();
            return;
          }

          this.activeDeckIdx = targetIdx;
          this.loadingTrackId = null;
          this.failedTrackId = null;
          this.deck = { kind: "playing", trackId: tr.id, startedAtMs: Date.now() };
          this.unlocked = true;
          this.unbindAutoUnlock();
          this.resumeAudioCtx();
          this.trackGainByIdx[targetIdx] = this.gainLinear(tr);
          this.cb.onTrackCommitted?.(tr);

          if (outgoing && outgoing !== target) {
            this.crossfade(outgoing, target, 350);
          } else {
            this.stopCrossfade(true);
            this.applyDeckGain(targetIdx, this.trackGainByIdx[targetIdx]);
          }
          this.preloadNext(this.nextTarget ?? this.cb.getRadio().next_track);
        } catch (err) {
          if (seq !== this.loadSeq) return;
          const name = err && typeof err === "object" ? (err as DOMException).name : "";
          this.loadingTrackId = null;
          if (name === "NotAllowedError") {
            console.warn(`MSE play blocked (NotAllowedError) for track #${tr.id}`);
            this.activeDeckIdx = targetIdx;
            this.failedTrackId = null;
            this.deck = { kind: "blocked", trackId: tr.id, reason: "autoplay" };
            this.bindAutoUnlock();
            this.cb.onTrackCommitted?.(tr);
            return;
          }
          if (name === "AbortError") {
            if (!activeSess.ac.signal.aborted) {
              console.warn(`MSE play aborted for track #${tr.id}`, err);
            }
            return;
          }
          console.warn(`MSE stream failed for track #${tr.id}`, err);
          this.teardownSession(targetIdx);
          this.failedTrackId = tr.id;
          // Keep UI/lyrics/progress aligned with the outgoing track if it is still playing audibly.
          if (!outgoingPlaying) {
            this.deck = { kind: "failed", trackId: tr.id };
            this.cb.onTrackCommitted?.(tr);
          }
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
      const desiredGain = this.gainLinear(tr);
      if (!this.isFading() && Math.abs(this.trackGainByIdx[curIdx] - desiredGain) > 0.005) {
        this.applyDeckGain(curIdx, desiredGain, 0.04);
      }
      if (!this.deckGains[curIdx] && !this.fadeTimer) {
        const wantedVol = this.effectiveVolume() * desiredGain;
        if (Math.abs(cur.volume - wantedVol) > 0.01) cur.volume = wantedVol;
      }
      const targetSec = this.serverTargetElapsed();
      const actualSec = curSess.startOffsetSec + cur.currentTime;
      const drift = targetSec - actualSec;
      const absDrift = Math.abs(drift);
      if (absDrift >= 3.0) {
        // Cooldown prevents weak-network re-seek spirals when buffering takes several seconds.
        const now = Date.now();
        if (now - this.lastDriftSeekAt >= 15000) {
          this.lastDriftSeekAt = now;
          this.teardownSession(curIdx);
          this.deck = IDLE_DECK;
          this.loadingTrackId = null;
          this.sync(true);
        }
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
    this.cancelStaleHeads(new Set());
    this.headCache.clear();
    this.unbindAutoUnlock();
    this.loadingTrackId = null;
    this.stopCrossfade(false);
    this.teardownSession(0);
    this.teardownSession(1);
    if (this.audioCtx) {
      void this.audioCtx.close().catch(() => {});
      this.audioCtx = null;
      this.masterGain = null;
      this.deckGains = [null, null];
    }
    this.deck = IDLE_DECK;
  }
}
