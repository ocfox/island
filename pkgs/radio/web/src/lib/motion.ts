import { cubicOut } from "svelte/easing";
import type { TransitionConfig } from "svelte/transition";

const TAB_OUT_MS = 130;
const TAB_IN_MS = 220;
const TAB_SCALE = 0.985;

function reducedMotion(): boolean {
  return (
    typeof window !== "undefined" &&
    window.matchMedia("(prefers-reduced-motion: reduce)").matches
  );
}

export interface TabMotionParams {
  dir?: number;
}

export function fadeThroughOut(_node: Element, params: TabMotionParams = {}): TransitionConfig {
  if (reducedMotion()) return { duration: 0, delay: 0 };
  const dir = params.dir ?? 0;
  return {
    duration: TAB_OUT_MS,
    easing: cubicOut,
    css: (t) => {
      const shift = dir * (1 - t) * -10;
      return `opacity: ${t};${dir ? ` transform: translateX(${shift}px);` : ""}`;
    },
  };
}

export function fadeThroughIn(_node: Element, params: TabMotionParams = {}): TransitionConfig {
  if (reducedMotion()) return { duration: 0, delay: 0 };
  const dir = params.dir ?? 0;
  return {
    duration: TAB_IN_MS,
    easing: cubicOut,
    css: (t) => {
      if (dir) {
        const shift = dir * (1 - t) * 12;
        return `opacity: ${t}; transform: translateX(${shift}px);`;
      }
      return `opacity: ${t}; transform: scale(${TAB_SCALE + (1 - TAB_SCALE) * t}); transform-origin: center top;`;
    },
  };
}
