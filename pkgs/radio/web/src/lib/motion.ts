import { cubicOut } from "svelte/easing";
import type { TransitionConfig } from "svelte/transition";

const EXIT_MS = 90;
const ENTER_MS = 210;
const ENTER_START_SCALE = 0.97;

function reducedMotion(): boolean {
  return (
    typeof window !== "undefined" &&
    window.matchMedia("(prefers-reduced-motion: reduce)").matches
  );
}

export function fadeThroughOut(_node: Element): TransitionConfig {
  if (reducedMotion()) return { duration: 0, delay: 0 };
  return {
    duration: EXIT_MS,
    easing: cubicOut,
    css: (t) => `opacity: ${t};`,
  };
}

export function fadeThroughIn(_node: Element): TransitionConfig {
  if (reducedMotion()) return { duration: 0, delay: 0 };
  return {
    delay: EXIT_MS,
    duration: ENTER_MS,
    easing: cubicOut,
    css: (t) =>
      `opacity: ${t}; transform: scale(${ENTER_START_SCALE + (1 - ENTER_START_SCALE) * t}); transform-origin: center top;`,
  };
}
