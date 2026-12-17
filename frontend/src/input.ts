import { useCallback, useEffect, useLayoutEffect, useRef } from "react";
import * as Service from "../bindings/github.com/mogu/remotedesk/internal/app/service";
// The DOM has a global InputEvent, so the protocol type is aliased. It is
// generated as an interface (input-only type), hence plain object literals.
import type { InputEvent as RemoteInput } from "../bindings/github.com/mogu/remotedesk/internal/protocol/models";
import { InputKind } from "../bindings/github.com/mogu/remotedesk/internal/protocol/models";
import { virtualKey } from "./keys";

// Remote input forwarding.
//
// Absolute mouse moves are coalesced to one event per animation frame: a raw
// mousemove stream is ~1000 events/s, which would saturate the tunnel and delay
// the keystrokes queued behind it. Keys and clicks are never dropped.
//
// In look mode (pointer lock) movement is sent as relative deltas instead.
// Those are coalesced into a short ~6ms window rather than rAF: a 16.7ms frame
// adds visible camera latency, while 6ms keeps the Wails bridge at ~166Hz max.

const WHEEL_NOTCH = 100; // px of scroll per notch
const LOOK_FLUSH_MS = 6;
const MAX_RELATIVE_DELTA = 2048;

function send(ev: RemoteInput) {
  // Failures mean the session just ended; the UI already shows that.
  void Service.SendInput(ev).catch(() => undefined);
}

export interface LookOptions {
  enabled: boolean;
  sensitivity: number;
}

export interface RemoteInputHandlers {
  tabIndex: number;
  onMouseMove: (e: React.MouseEvent<HTMLDivElement>) => void;
  onMouseDown: (e: React.MouseEvent<HTMLDivElement>) => void;
  onMouseUp: (e: React.MouseEvent<HTMLDivElement>) => void;
  onMouseLeave: (e: React.MouseEvent<HTMLDivElement>) => void;
  onWheel: (e: React.WheelEvent<HTMLDivElement>) => void;
  onKeyDown: (e: React.KeyboardEvent<HTMLDivElement>) => void;
  onKeyUp: (e: React.KeyboardEvent<HTMLDivElement>) => void;
  onBlur: () => void;
  onContextMenu: (e: React.MouseEvent<HTMLDivElement>) => void;
}

/** useRemoteInput forwards mouse and keyboard events to the connected host. */
export function useRemoteInput(monitor: number, active: boolean, look?: LookOptions): RemoteInputHandlers {
  const lookMode = look?.enabled ?? false;
  const sensitivity = look?.sensitivity ?? 1;

  const held = useRef(new Set<number>()); // pressed VK codes
  const buttons = useRef(new Set<number>()); // pressed mouse buttons
  const pending = useRef<{ x: number; y: number } | null>(null);
  const raf = useRef(0);
  const wheelAcc = useRef(0);

  // Relative-mouse accumulator: keeps the fractional remainder between flushes.
  const acc = useRef({ x: 0, y: 0 });
  const lookTimer = useRef(0);
  // Set when pointer lock ends so the browser's first absolute mousemove does
  // not teleport the remote cursor.
  const suppressNextMove = useRef(false);
  const wasLook = useRef(false);

  const releaseAll = useCallback(() => {
    for (const btn of buttons.current) send({ kind: InputKind.InputMouseButton, button: btn, down: false });
    buttons.current.clear();
    for (const vk of held.current) send({ kind: InputKind.InputKey, keyCode: vk, down: false });
    held.current.clear();
  }, []);

  const cancelLookFlush = useCallback(() => {
    if (lookTimer.current) {
      window.clearTimeout(lookTimer.current);
      lookTimer.current = 0;
    }
  }, []);

  // Never leave a key or button stuck down: a dropped keyup would make the
  // remote machine type in caps forever or drag the mouse across the screen.
  useEffect(() => {
    if (!active) {
      releaseAll();
      cancelLookFlush();
      acc.current.x = 0;
      acc.current.y = 0;
      return;
    }
    return () => {
      releaseAll();
      if (raf.current) cancelAnimationFrame(raf.current);
      raf.current = 0;
      pending.current = null;
      cancelLookFlush();
      acc.current.x = 0;
      acc.current.y = 0;
    };
  }, [active, releaseAll, cancelLookFlush]);

  // Look mode transitions. Layout effect so the suppress flag and release are
  // in place before the next mouse event after pointer lock ends.
  useLayoutEffect(() => {
    if (lookMode) {
      wasLook.current = true;
      // Drop any absolute move still waiting for rAF so entering look mode
      // cannot teleport the remote cursor.
      if (raf.current) cancelAnimationFrame(raf.current);
      raf.current = 0;
      pending.current = null;
      return;
    }
    if (!wasLook.current) return;
    wasLook.current = false;
    cancelLookFlush();
    acc.current.x = 0;
    acc.current.y = 0;
    suppressNextMove.current = true;
    releaseAll();
  }, [lookMode, releaseAll, cancelLookFlush]);

  const flushMove = useCallback(() => {
    raf.current = 0;
    const p = pending.current;
    pending.current = null;
    if (p) send({ kind: InputKind.InputMouseMove, monitor, x: p.x, y: p.y });
  }, [monitor]);

  const flushRelative = useCallback(() => {
    lookTimer.current = 0;
    const a = acc.current;
    // Truncate toward zero and keep the fractional remainder so slow movement
    // with a low sensitivity still accumulates instead of rounding to zero.
    const dxRaw = Math.trunc(a.x);
    const dyRaw = Math.trunc(a.y);
    a.x -= dxRaw;
    a.y -= dyRaw;
    if (dxRaw === 0 && dyRaw === 0) return;
    const clamp = (v: number) =>
      Math.max(-MAX_RELATIVE_DELTA, Math.min(MAX_RELATIVE_DELTA, v));
    send({
      kind: InputKind.InputMouseRelative,
      deltaX: clamp(dxRaw),
      deltaY: clamp(dyRaw),
    });
  }, []);

  const norm = (e: React.MouseEvent<HTMLDivElement>) => {
    const r = e.currentTarget.getBoundingClientRect();
    if (r.width <= 0 || r.height <= 0) return null;
    const x = Math.min(1, Math.max(0, (e.clientX - r.left) / r.width));
    const y = Math.min(1, Math.max(0, (e.clientY - r.top) / r.height));
    return { x, y };
  };

  const onMouseMove = (e: React.MouseEvent<HTMLDivElement>) => {
    if (!active) return;
    if (lookMode) {
      if (e.movementX === 0 && e.movementY === 0) return;
      acc.current.x += e.movementX * sensitivity;
      acc.current.y += e.movementY * sensitivity;
      if (!lookTimer.current) lookTimer.current = window.setTimeout(flushRelative, LOOK_FLUSH_MS);
      return;
    }
    if (suppressNextMove.current) {
      suppressNextMove.current = false;
      return;
    }
    const p = norm(e);
    if (!p) return;
    pending.current = p;
    if (!raf.current) raf.current = requestAnimationFrame(flushMove);
  };

  const onMouseDown = (e: React.MouseEvent<HTMLDivElement>) => {
    e.preventDefault();
    e.currentTarget.focus();
    if (!active) return;
    if (!lookMode) {
      suppressNextMove.current = false;
      const p = norm(e);
      if (p) send({ kind: InputKind.InputMouseMove, monitor, x: p.x, y: p.y });
    }
    buttons.current.add(e.button);
    send({ kind: InputKind.InputMouseButton, button: e.button, down: true });
  };

  const onMouseUp = (e: React.MouseEvent<HTMLDivElement>) => {
    if (!active) return;
    e.preventDefault();
    if (!buttons.current.delete(e.button)) return;
    send({ kind: InputKind.InputMouseButton, button: e.button, down: false });
  };

  const onMouseLeave = () => {
    // Pointer lock can still fire leave events; the cursor is captured, so a
    // leave must not release held mouse buttons in look mode.
    if (lookMode) return;
    // Dragging out of the surface would otherwise leave the button held.
    for (const btn of buttons.current) send({ kind: InputKind.InputMouseButton, button: btn, down: false });
    buttons.current.clear();
  };

  const onWheel = (e: React.WheelEvent<HTMLDivElement>) => {
    if (!active) return;
    e.preventDefault();
    let d = e.deltaY;
    if (e.deltaMode === 1) d *= 40; // lines
    else if (e.deltaMode === 2) d *= 800; // pages
    wheelAcc.current += d;
    const notches = Math.trunc(wheelAcc.current / WHEEL_NOTCH);
    if (notches === 0) return;
    wheelAcc.current -= notches * WHEEL_NOTCH;
    // deltaY grows downwards; the protocol counts positive as scroll up.
    send({ kind: InputKind.InputMouseWheel, wheelDy: -notches });
  };

  const onKeyDown = (e: React.KeyboardEvent<HTMLDivElement>) => {
    if (!active) return;
    if (lookMode) {
      // Esc is reserved by the browser for leaving pointer lock; never forward
      // it while look mode is active.
      if (e.code === "Escape") {
        e.preventDefault();
        e.stopPropagation();
        return;
      }
      // Moonlight-style capture release hotkey. Consume it so the host never
      // sees the combination; held modifiers are released when look mode ends.
      if (e.ctrlKey && e.altKey && e.shiftKey) {
        e.preventDefault();
        e.stopPropagation();
        if (document.pointerLockElement) document.exitPointerLock();
        return;
      }
    }
    const vk = virtualKey(e.code);
    if (!vk) return;
    e.preventDefault();
    e.stopPropagation();
    // Autorepeat sends keydown without a matching keyup; forwarding each one is
    // correct, but the held set must not grow.
    held.current.add(vk);
    send({ kind: InputKind.InputKey, keyCode: vk, down: true });
  };

  const onKeyUp = (e: React.KeyboardEvent<HTMLDivElement>) => {
    if (!active) return;
    if (lookMode && e.code === "Escape") {
      e.preventDefault();
      e.stopPropagation();
      return;
    }
    const vk = virtualKey(e.code);
    if (!vk) return;
    e.preventDefault();
    e.stopPropagation();
    // Only release keys we actually forwarded: a hotkey/exit may have already
    // cleared the held set.
    if (!held.current.delete(vk)) return;
    send({ kind: InputKind.InputKey, keyCode: vk, down: false });
  };

  const onBlur = () => {
    releaseAll();
    if (lookMode) {
      cancelLookFlush();
      acc.current.x = 0;
      acc.current.y = 0;
    }
  };

  const onContextMenu = (e: React.MouseEvent<HTMLDivElement>) => e.preventDefault();

  return {
    tabIndex: 0,
    onMouseMove,
    onMouseDown,
    onMouseUp,
    onMouseLeave,
    onWheel,
    onKeyDown,
    onKeyUp,
    onBlur,
    onContextMenu,
  };
}
