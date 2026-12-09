import { useCallback, useEffect, useRef } from "react";
import * as Service from "../bindings/github.com/mogu/remotedesk/internal/app/service";
// The DOM has a global InputEvent, so the protocol type is aliased. It is
// generated as an interface (input-only type), hence plain object literals.
import type { InputEvent as RemoteInput } from "../bindings/github.com/mogu/remotedesk/internal/protocol/models";
import { InputKind } from "../bindings/github.com/mogu/remotedesk/internal/protocol/models";
import { virtualKey } from "./keys";

// Remote input forwarding.
//
// Mouse moves are coalesced to one event per animation frame: a raw mousemove
// stream is ~1000 events/s, which would saturate the tunnel and delay the
// keystrokes queued behind it. Keys and clicks are never dropped.

const WHEEL_NOTCH = 100; // px of scroll per notch

function send(ev: RemoteInput) {
  // Failures mean the session just ended; the UI already shows that.
  void Service.SendInput(ev).catch(() => undefined);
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
export function useRemoteInput(monitor: number, active: boolean): RemoteInputHandlers {
  const held = useRef(new Set<number>()); // pressed VK codes
  const buttons = useRef(new Set<number>()); // pressed mouse buttons
  const pending = useRef<{ x: number; y: number } | null>(null);
  const raf = useRef(0);
  const wheelAcc = useRef(0);

  const releaseAll = useCallback(() => {
    for (const btn of buttons.current) send({ kind: InputKind.InputMouseButton, button: btn, down: false });
    buttons.current.clear();
    for (const vk of held.current) send({ kind: InputKind.InputKey, keyCode: vk, down: false });
    held.current.clear();
  }, []);

  // Never leave a key or button stuck down: a dropped keyup would make the
  // remote machine type in caps forever or drag the mouse across the screen.
  useEffect(() => {
    if (!active) {
      releaseAll();
      return;
    }
    return () => {
      releaseAll();
      if (raf.current) cancelAnimationFrame(raf.current);
      raf.current = 0;
      pending.current = null;
    };
  }, [active, releaseAll]);

  const flushMove = useCallback(() => {
    raf.current = 0;
    const p = pending.current;
    pending.current = null;
    if (p) send({ kind: InputKind.InputMouseMove, monitor, x: p.x, y: p.y });
  }, [monitor]);

  const norm = (e: React.MouseEvent<HTMLDivElement>) => {
    const r = e.currentTarget.getBoundingClientRect();
    if (r.width <= 0 || r.height <= 0) return null;
    const x = Math.min(1, Math.max(0, (e.clientX - r.left) / r.width));
    const y = Math.min(1, Math.max(0, (e.clientY - r.top) / r.height));
    return { x, y };
  };

  const onMouseMove = (e: React.MouseEvent<HTMLDivElement>) => {
    if (!active) return;
    const p = norm(e);
    if (!p) return;
    pending.current = p;
    if (!raf.current) raf.current = requestAnimationFrame(flushMove);
  };

  const onMouseDown = (e: React.MouseEvent<HTMLDivElement>) => {
    e.preventDefault();
    e.currentTarget.focus();
    if (!active) return;
    const p = norm(e);
    if (p) send({ kind: InputKind.InputMouseMove, monitor, x: p.x, y: p.y });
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
    const vk = virtualKey(e.code);
    if (!vk) return;
    e.preventDefault();
    e.stopPropagation();
    held.current.delete(vk);
    send({ kind: InputKind.InputKey, keyCode: vk, down: false });
  };

  const onBlur = () => releaseAll();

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
