function prefersReducedMotion(): boolean {
  return window.matchMedia("(prefers-reduced-motion: reduce)").matches;
}

/** Pointer-coordinate MD3 ripple attachment. */
export function ripple(node: HTMLElement): () => void {
  const activeCleanups = new Set<() => void>();

  const onPointerDown = (e: PointerEvent) => {
    if (e.button !== 0 || prefersReducedMotion()) return;
    const rect = node.getBoundingClientRect();
    const size = Math.max(rect.width, rect.height) * 2.1;
    const span = document.createElement("span");
    span.className = "md-ripple";
    span.style.width = `${size}px`;
    span.style.height = `${size}px`;
    span.style.left = `${e.clientX - rect.left - size / 2}px`;
    span.style.top = `${e.clientY - rect.top - size / 2}px`;
    node.appendChild(span);

    let fadeAnim: Animation | null = null;
    let removed = false;

    const removeSpan = () => {
      if (removed) return;
      removed = true;
      fadeAnim = null;
      activeCleanups.delete(teardown);
      span.remove();
    };

    const detach = () => {
      node.removeEventListener("pointerup", cleanup);
      node.removeEventListener("pointercancel", cleanup);
      node.removeEventListener("pointerleave", cleanup);
    };

    const cleanup = () => {
      detach();
      if (prefersReducedMotion()) {
        removeSpan();
        return;
      }
      fadeAnim = span.animate([{ opacity: 0 }], {
        duration: 200,
        easing: "cubic-bezier(0.34, 0.8, 0.34, 1)",
        fill: "forwards",
      });
      fadeAnim.finished.then(removeSpan, removeSpan);
    };

    const teardown = () => {
      detach();
      fadeAnim?.cancel();
      removeSpan();
    };

    activeCleanups.add(teardown);
    node.addEventListener("pointerup", cleanup);
    node.addEventListener("pointercancel", cleanup);
    node.addEventListener("pointerleave", cleanup);
  };

  node.addEventListener("pointerdown", onPointerDown);
  return () => {
    node.removeEventListener("pointerdown", onPointerDown);
    for (const teardown of activeCleanups) teardown();
    activeCleanups.clear();
  };
}

/** Spring swell + gentle pointer pull via pointer capture. */
export function elasticPress(node: HTMLElement): () => void {
  let activeId: number | null = null;
  let startX = 0;
  let startY = 0;
  let gain = 0;

  const apply = (sx: number, sy: number, tx = 0, ty = 0) => {
    node.style.transform = `translate3d(${tx.toFixed(2)}px, ${ty.toFixed(2)}px, 0) scale(${sx.toFixed(4)}, ${sy.toFixed(4)})`;
  };

  const onDown = (e: PointerEvent) => {
    if (e.button !== 0 || prefersReducedMotion()) return;
    activeId = e.pointerId;
    startX = e.clientX;
    startY = e.clientY;
    try {
      node.setPointerCapture(e.pointerId);
    } catch {
      /* ignore synthetic events */
    }
    const rect = node.getBoundingClientRect();
    const side = Math.max(rect.width, rect.height, 40);
    gain = Math.min(0.055, 6 / side);
    apply(1 + gain, 1 + gain);
  };

  const onMove = (e: PointerEvent) => {
    if (activeId !== e.pointerId) return;
    const dx = Math.max(-4, Math.min(4, (e.clientX - startX) * 0.12));
    const dy = Math.max(-3, Math.min(3, (e.clientY - startY) * 0.12));
    apply(1 + gain, 1 + gain, dx, dy);
  };

  const release = (e: PointerEvent) => {
    if (activeId !== e.pointerId) return;
    activeId = null;
    node.style.transform = "";
  };

  node.classList.add("md-elastic");
  node.addEventListener("pointerdown", onDown);
  node.addEventListener("pointermove", onMove);
  node.addEventListener("pointerup", release);
  node.addEventListener("pointercancel", release);
  node.addEventListener("lostpointercapture", release);

  return () => {
    activeId = null;
    node.style.transform = "";
    node.removeEventListener("pointerdown", onDown);
    node.removeEventListener("pointermove", onMove);
    node.removeEventListener("pointerup", release);
    node.removeEventListener("pointercancel", release);
    node.removeEventListener("lostpointercapture", release);
  };
}
