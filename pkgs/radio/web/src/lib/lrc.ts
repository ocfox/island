export interface LyricWord {
  time: number;
  text: string;
}

export interface LyricLine {
  time: number;
  text: string;
  words?: LyricWord[];
}

const TIME_RE = /\[(\d{1,2}):(\d{2})(?:[.:](\d{1,3}))?\]/g;
const WORD_TIME_RE = /<(\d{1,2}):(\d{2})(?:[.:](\d{1,3}))?>/g;
const OFFSET_RE = /^\[offset:\s*([+-]?\d+)\s*\]$/i;

function parseStamp(min: string, sec: string, frac?: string): number {
  return Number(min) * 60 + Number(sec) + (frac ? Number(frac.padEnd(3, "0")) / 1000 : 0);
}

function parseEnhancedWords(body: string, offsetSec: number): LyricWord[] | undefined {
  WORD_TIME_RE.lastIndex = 0;
  const matches = [...body.matchAll(WORD_TIME_RE)];
  if (matches.length === 0) return undefined;
  const words: LyricWord[] = [];
  for (let i = 0; i < matches.length; i++) {
    const m = matches[i];
    const start = (m.index ?? 0) + m[0].length;
    const end = i + 1 < matches.length ? (matches[i + 1].index ?? body.length) : body.length;
    const text = body.slice(start, end);
    if (!text) continue;
    words.push({
      time: Math.max(0, parseStamp(m[1], m[2], m[3]) + offsetSec),
      text,
    });
  }
  return words.length > 0 ? words : undefined;
}

export function parseLRC(raw: string): LyricLine[] {
  let offsetSec = 0;
  const out: LyricLine[] = [];
  for (const rawLine of raw.split(/\r?\n/)) {
    const line = rawLine.trim();
    if (!line) continue;
    const offMatch = OFFSET_RE.exec(line);
    if (offMatch) {
      offsetSec = Number(offMatch[1]) / 1000;
      continue;
    }
    TIME_RE.lastIndex = 0;
    const times: number[] = [];
    let match: RegExpExecArray | null;
    while ((match = TIME_RE.exec(line)) !== null) {
      times.push(Math.max(0, parseStamp(match[1], match[2], match[3]) + offsetSec));
    }
    const body = line.replace(TIME_RE, "").trim();
    const words = parseEnhancedWords(body, offsetSec);
    const text = body.replace(WORD_TIME_RE, "").trim();
    if (times.length === 0 || !text) continue;
    for (const time of times) {
      out.push({ time, text, words });
    }
  }
  out.sort((a, b) => a.time - b.time);
  return out;
}

export function fmtTime(sec: number): string {
  if (!Number.isFinite(sec) || sec < 0) return "0:00";
  const total = Math.floor(sec);
  const m = Math.floor(total / 60);
  const s = total % 60;
  return `${m}:${String(s).padStart(2, "0")}`;
}
