import type { RadioSnapshot, Track } from "./types";

const SILENT_WAV =
  "data:audio/wav;base64,UklGRigAAABXQVZFZm10IBIAAAABAAEARKwAAIhYAQACABAAAABkYXRhAgAAAAEA";

export interface AudioCallbacks {
  getRadio: () => RadioSnapshot;
  getServerOffsetMs: () => number;
  onError: (msg: string) => void;
  onTrackCommitted?: (track: Track) => void;
}

type FetchSlot =
  | { kind: "empty" }
  | { kind: "loading"; trackId: number; ac: AbortController; promise: Promise<string | null> }
  | { kind: "ready"; trackId: number; blobUrl: string };

type DeckState =
  | { kind: "idle" }
  | { kind: "playing"; trackId: number; startedAtMs: number; blobUrl: string | null }
  | { kind: "blocked"; trackId: number; reason: "autoplay" | "external_pause"; blobUrl: string | null }
  | { kind: "failed"; trackId: number };

const EMPTY_SLOT: FetchSlot = { kind: "empty" };
const IDLE_DECK: DeckState = { kind: "idle" };

/**
 * Data-structure-driven audio engine for small (3-6 MB) immutable tracks.
 * Every mutable lifecycle resource lives inside either `deck` (DeckState) or
 * `incoming`/`prefetch` (FetchSlot), making invalid state combinations unrepresentable
 * and guaranteeing every AbortController and Blob URL is released on transition.
 */
export class AudioEngine {
  deckA: HTMLAudioElement | null = null;
  deckB: HTMLAudioElement | null = null;

  private deck = $state<DeckState>(IDLE_DECK);
  private incoming = $state<FetchSlot>(EMPTY_SLOT);
  private prefetch: FetchSlot = EMPTY_SLOT;

  readonly tuned = $derived(this.deck.kind !== "blocked");
  readonly needsGesture = $derived(this.deck.kind === "blocked");
  readonly activeTrackId = $derived(
    this.deck.kind === "playing" || this.deck.kind === "blocked" ? this.deck.trackId : null,
  );
  readonly bufferingNext = $derived(this.incoming.kind === "loading");

  volume = $state(1);
  muted = $state(false);
  readonly volPct = $derived(Math.round((this.muted ? 0 : this.volume) * 100));

  private activeDeckIdx = 0;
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

  activeDeck(): HTMLAudioElement | null {
    return this.activeDeckIdx === 0 ? this.deckA : this.deckB;
  }

  private spareDeck(): HTMLAudioElement | null {
    return this.activeDeckIdx === 0 ? this.deckB : this.deckA;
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

  private releaseSlot(slot: FetchSlot) {
    if (slot.kind === "loading") slot.ac.abort();
    else if (slot.kind === "ready") URL.revokeObjectURL(slot.blobUrl);
  }

  private setIncoming(next: FetchSlot) {
    if (this.incoming !== next) this.releaseSlot(this.incoming);
    this.incoming = next;
  }

  private setPrefetch(next: FetchSlot) {
    if (this.prefetch !== next) this.releaseSlot(this.prefetch);
    this.prefetch = next;
  }

  private takePrefetch(trackId: number): FetchSlot {
    if (
      (this.prefetch.kind === "ready" || this.prefetch.kind === "loading") &&
      this.prefetch.trackId === trackId
    ) {
      const slot = this.prefetch;
      this.prefetch = EMPTY_SLOT; // ownership transferred; do NOT abort/revoke
      return slot;
    }
    this.setPrefetch(EMPTY_SLOT);
    return EMPTY_SLOT;
  }

  private deckBlobUrl(state: DeckState): string | null {
    return state.kind === "playing" || state.kind === "blocked" ? state.blobUrl : null;
  }

  private setDeck(next: DeckState) {
    const prevUrl = this.deckBlobUrl(this.deck);
    const nextUrl = this.deckBlobUrl(next);
    if (prevUrl && prevUrl !== nextUrl) URL.revokeObjectURL(prevUrl);
    this.deck = next;
  }

  private markInternalPause(ms = 350) {
    this.suppressPauseUntil = Math.max(this.suppressPauseUntil, Date.now() + ms);
    if (this.externalPauseTimer) {
      clearTimeout(this.externalPauseTimer);
      this.externalPauseTimer = null;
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
      if (t >= 1) this.stopCrossfade(true);
    }, 20);
  }

  private shouldPrefetch(elapsedSec: number, durationSec: number): boolean {
    if (this.deck.kind === "playing" && Date.now() - this.deck.startedAtMs >= 15000) return true;
    if (elapsedSec >= 15) return true;
    return durationSec > 0 && durationSec - elapsedSec <= 30;
  }

  private startPrefetch(tr: Track) {
    if (!tr.audio_url || tr.id === this.activeTrackId) return;
    if (this.incoming.kind === "loading" && this.incoming.trackId === tr.id) return;
    if (
      (this.prefetch.kind === "loading" || this.prefetch.kind === "ready") &&
      this.prefetch.trackId === tr.id
    ) {
      return;
    }

    const ac = new AbortController();
    const tid = tr.id;
    const url = tr.audio_url;
    const promise = (async (): Promise<string | null> => {
      try {
        const resp = await fetch(url, { credentials: "same-origin", signal: ac.signal });
        if (!resp.ok) throw new Error(`HTTP ${resp.status}`);
        const blob = await resp.blob();
        if (ac.signal.aborted) return null;
        return URL.createObjectURL(blob);
      } catch {
        return null;
      }
    })();

    this.setPrefetch({ kind: "loading", trackId: tid, ac, promise });

    void promise.then((blobUrl) => {
      // Only update prefetch slot if ownership wasn't transferred to `incoming`.
      if (this.prefetch.kind !== "loading" || this.prefetch.ac !== ac) return;
      if (!blobUrl || this.activeTrackId === tid || this.nextTarget?.id !== tid) {
        if (blobUrl) URL.revokeObjectURL(blobUrl);
        this.setPrefetch(EMPTY_SLOT);
        return;
      }
      this.setPrefetch({ kind: "ready", trackId: tid, blobUrl });
    });
  }

  preloadNext(
    nextTr: Track | null | undefined,
    elapsedSec = this.serverTargetElapsed(),
    durationSec = this.cb.getRadio().duration,
  ) {
    this.nextTarget = nextTr ?? null;
    if (!nextTr?.audio_url || nextTr.id === this.activeTrackId) {
      this.setPrefetch(EMPTY_SLOT);
      return;
    }
    if (
      (this.prefetch.kind === "loading" || this.prefetch.kind === "ready") &&
      this.prefetch.trackId !== nextTr.id
    ) {
      this.setPrefetch(EMPTY_SLOT);
    }
    if (this.shouldPrefetch(elapsedSec, durationSec)) this.startPrefetch(nextTr);
  }

  tickPreload(elapsedSec: number, durationSec: number) {
    if (!this.tuned || this.bufferingNext || this.fadeTimer) return;
    const nextTr = this.nextTarget ?? this.cb.getRadio().next_track ?? null;
    if (!nextTr?.audio_url || nextTr.id === this.activeTrackId) return;
    if (this.shouldPrefetch(elapsedSec, durationSec)) this.startPrefetch(nextTr);
  }

  pauseForExternal() {
    this.markInternalPause(400);
    this.loadSeq++;
    this.setIncoming(EMPTY_SLOT);
    this.stopCrossfade(true);
    const cur = this.activeDeck();
    if (cur && !cur.paused) cur.pause();
    const tid = this.activeTrackId ?? this.cb.getRadio().track?.id ?? 0;
    const blobUrl = this.deckBlobUrl(this.deck);
    if (tid > 0) {
      this.setDeck({ kind: "blocked", trackId: tid, reason: "external_pause", blobUrl });
    } else {
      this.setDeck(IDLE_DECK);
    }
    this.bindAutoUnlock();
  }

  handleDeckPause(el: HTMLAudioElement) {
    if (el !== this.activeDeck() || el.ended) return;
    if (this.deck.kind !== "playing" || this.fadeTimer || this.bufferingNext) return;
    if (Date.now() < this.suppressPauseUntil || this.cb.getRadio().status !== "play") return;
    if (this.externalPauseTimer) clearTimeout(this.externalPauseTimer);
    this.externalPauseTimer = setTimeout(() => {
      this.externalPauseTimer = null;
      if (el !== this.activeDeck() || !el.paused || el.ended) return;
      if (this.deck.kind !== "playing" || this.fadeTimer || this.bufferingNext) return;
      if (Date.now() < this.suppressPauseUntil || this.cb.getRadio().status !== "play") return;
      this.pauseForExternal();
    }, 150);
  }

  setTuned(next: boolean) {
    if (!this.deckA && !this.deckB) return;
    if (!next) {
      this.markInternalPause(400);
      this.loadSeq++;
      this.setIncoming(EMPTY_SLOT);
      this.setPrefetch(EMPTY_SLOT);
      this.stopCrossfade(false);
      for (const el of [this.deckA, this.deckB]) {
        if (!el) continue;
        el.pause();
        el.currentTime = 0;
        el.playbackRate = 1.0;
      }
      this.setDeck(IDLE_DECK);
      this.nextTarget = null;
      return;
    }
    this.markInternalPause(350);
    if (this.deck.kind === "blocked") {
      this.setDeck({
        kind: "playing",
        trackId: this.deck.trackId,
        startedAtMs: Date.now(),
        blobUrl: this.deck.blobUrl,
      });
    } else if (this.deck.kind === "failed") {
      this.setDeck(IDLE_DECK);
    }
    const r = this.cb.getRadio();
    if (r.track?.audio_url && r.status === "play") this.sync(false);
  }

  reset() {
    this.markInternalPause(400);
    this.loadSeq++;
    this.setIncoming(EMPTY_SLOT);
    this.setPrefetch(EMPTY_SLOT);
    this.stopCrossfade(false);
    for (const el of [this.deckA, this.deckB]) {
      if (!el) continue;
      el.pause();
      el.currentTime = 0;
    }
    this.setDeck(IDLE_DECK);
    this.nextTarget = null;
  }

  private async playOnDeck(
    target: HTMLAudioElement,
    outgoing: HTMLAudioElement | null,
    tr: Track,
    blobUrl: string | null,
    srcUrl: string,
    seq: number,
  ) {
    if (seq !== this.loadSeq) {
      if (blobUrl && blobUrl !== this.deckBlobUrl(this.deck)) URL.revokeObjectURL(blobUrl);
      return;
    }

    this.markInternalPause(350);
    target.pause();
    target.src = srcUrl;
    target.preload = "auto";
    target.muted = false;
    target.playbackRate = 1.0;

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

    if (seq !== this.loadSeq) {
      if (blobUrl && blobUrl !== this.deckBlobUrl(this.deck)) URL.revokeObjectURL(blobUrl);
      return;
    }

    const pos = this.serverTargetElapsed();
    const seekThreshold = blobUrl ? 0.35 : 2.0;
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
      if (target !== this.activeDeck()) this.activeDeckIdx = this.activeDeckIdx === 0 ? 1 : 0;
      this.setIncoming(EMPTY_SLOT);
      this.setDeck({ kind: "blocked", trackId: tr.id, reason: "autoplay", blobUrl });
      this.bindAutoUnlock();
      this.cb.onTrackCommitted?.(tr);
      return;
    }

    await target.play();
    if (seq !== this.loadSeq) {
      this.markInternalPause(300);
      target.pause();
      if (blobUrl && blobUrl !== this.deckBlobUrl(this.deck)) URL.revokeObjectURL(blobUrl);
      return;
    }

    if (target !== this.activeDeck()) this.activeDeckIdx = this.activeDeckIdx === 0 ? 1 : 0;
    this.setIncoming(EMPTY_SLOT);
    this.setDeck({ kind: "playing", trackId: tr.id, startedAtMs: Date.now(), blobUrl });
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
  }

  sync(forceReload = false) {
    if (!forceReload && this.deck.kind === "blocked") return;
    const r = this.cb.getRadio();
    const tr = r.track ?? null;
    const cur = this.activeDeck();
    if (!tr || !tr.audio_url || r.status === "stop") {
      this.markInternalPause(400);
      this.setIncoming(EMPTY_SLOT);
      this.stopCrossfade(true);
      cur?.pause();
      return;
    }
    if (r.status === "loading") return;

    const currentId = this.activeTrackId;
    const needLoad =
      currentId !== tr.id ||
      (forceReload && !cur?.currentSrc) ||
      Boolean(cur?.error);

    if (needLoad) {
      const alreadyLoading = this.incoming.kind === "loading" && this.incoming.trackId === tr.id;
      const alreadyFailed = this.deck.kind === "failed" && this.deck.trackId === tr.id;
      if (!forceReload && (alreadyLoading || alreadyFailed)) return;

      const outgoing = cur;
      const spare = this.spareDeck();
      const target =
        outgoing && !outgoing.paused && outgoing.readyState >= 2 && spare
          ? spare
          : (cur ?? spare);
      if (!target) return;

      const seq = ++this.loadSeq;
      const handed = this.takePrefetch(tr.id);
      let ac: AbortController;
      let promise: Promise<string | null>;
      let readyBlobUrl: string | null = null;

      if (handed.kind === "ready") {
        readyBlobUrl = handed.blobUrl;
        ac = new AbortController();
        promise = Promise.resolve(readyBlobUrl);
      } else if (handed.kind === "loading") {
        // Seamlessly adopt the in-flight prefetch request without aborting or restarting it.
        ac = handed.ac;
        promise = handed.promise;
      } else {
        ac = new AbortController();
        promise = (async () => {
          const resp = await fetch(tr.audio_url!, {
            credentials: "same-origin",
            signal: ac.signal,
          });
          if (!resp.ok) throw new Error(`HTTP ${resp.status}`);
          const blob = await resp.blob();
          if (ac.signal.aborted) return null;
          return URL.createObjectURL(blob);
        })();
      }
      this.setIncoming({ kind: "loading", trackId: tr.id, ac, promise });

      void (async () => {
        let blobUrl = readyBlobUrl;
        try {
          if (!blobUrl) {
            blobUrl = await promise;
            if (!blobUrl && !ac.signal.aborted && seq === this.loadSeq) {
              throw new Error("empty blob fetch");
            }
          }
          if (!blobUrl || ac.signal.aborted || seq !== this.loadSeq) {
            if (blobUrl && blobUrl !== this.deckBlobUrl(this.deck)) URL.revokeObjectURL(blobUrl);
            return;
          }
          await this.playOnDeck(target, outgoing, tr, blobUrl, blobUrl, seq);
        } catch (err) {
          if (ac.signal.aborted || seq !== this.loadSeq) {
            if (blobUrl && blobUrl !== this.deckBlobUrl(this.deck)) URL.revokeObjectURL(blobUrl);
            return;
          }
          const name = err && typeof err === "object" ? (err as DOMException).name : "";
          if (name === "NotAllowedError") {
            console.warn(`audio play blocked (NotAllowedError) for track #${tr.id}`);
            if (target !== this.activeDeck()) this.activeDeckIdx = this.activeDeckIdx === 0 ? 1 : 0;
            this.setIncoming(EMPTY_SLOT);
            this.setDeck({ kind: "blocked", trackId: tr.id, reason: "autoplay", blobUrl });
            this.bindAutoUnlock();
            this.cb.onTrackCommitted?.(tr);
            return;
          }
          if (name === "AbortError") {
            console.warn(`audio aborted for track #${tr.id}`, err);
            this.setIncoming(EMPTY_SLOT);
            return;
          }
          if (!blobUrl && tr.audio_url) {
            console.warn(`blob fetch failed for track #${tr.id}, falling back to stream`, err);
            try {
              await this.playOnDeck(target, outgoing, tr, null, tr.audio_url, seq);
              return;
            } catch (fbErr) {
              console.warn(`fallback stream failed for track #${tr.id}`, fbErr);
            }
          }
          if (blobUrl && blobUrl !== this.deckBlobUrl(this.deck)) URL.revokeObjectURL(blobUrl);
          this.setIncoming(EMPTY_SLOT);
          this.setDeck({ kind: "failed", trackId: tr.id });
          this.cb.onTrackCommitted?.(tr);
          this.cb.onError("音频暂不可用");
        }
      })();
      return;
    }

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
          this.setDeck({
            kind: "blocked",
            trackId: tr.id,
            reason: "autoplay",
            blobUrl: this.deckBlobUrl(this.deck),
          });
          this.bindAutoUnlock();
        } else if (name !== "AbortError") {
          console.warn("audio resume failed:", err);
        }
      });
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
    this.setIncoming(EMPTY_SLOT);
    this.setPrefetch(EMPTY_SLOT);
    this.stopCrossfade(false);
    this.setDeck(IDLE_DECK);
  }
}
