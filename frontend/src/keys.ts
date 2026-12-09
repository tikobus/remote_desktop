// Maps physical key positions (KeyboardEvent.code) to Windows virtual-key
// codes. Physical positions are used so a remote shortcut lands on the same key
// regardless of the viewer's keyboard layout.
//
// The host injects these VKs with SendInput; anything not in this table is
// dropped, which is preferable to guessing and typing the wrong character.
const named: Record<string, number> = {
  Backspace: 0x08,
  Tab: 0x09,
  Enter: 0x0d,
  NumpadEnter: 0x0d,
  ShiftLeft: 0xa0,
  ShiftRight: 0xa1,
  ControlLeft: 0xa2,
  ControlRight: 0xa3,
  AltLeft: 0xa4,
  AltRight: 0xa5,
  MetaLeft: 0x5b,
  MetaRight: 0x5c,
  ContextMenu: 0x5d,
  CapsLock: 0x14,
  Escape: 0x1b,
  Space: 0x20,
  Pause: 0x13,
  PrintScreen: 0x2c,
  ScrollLock: 0x91,
  NumLock: 0x90,
  Insert: 0x2d,
  Delete: 0x2e,
  Home: 0x24,
  End: 0x23,
  PageUp: 0x21,
  PageDown: 0x22,
  ArrowLeft: 0x25,
  ArrowUp: 0x26,
  ArrowRight: 0x27,
  ArrowDown: 0x28,
  Semicolon: 0xba,
  Equal: 0xbb,
  Comma: 0xbc,
  Minus: 0xbd,
  Period: 0xbe,
  Slash: 0xbf,
  Backquote: 0xc0,
  BracketLeft: 0xdb,
  Backslash: 0xdc,
  BracketRight: 0xdd,
  Quote: 0xde,
  IntlBackslash: 0xe2,
  NumpadMultiply: 0x6a,
  NumpadAdd: 0x6b,
  NumpadSubtract: 0x6d,
  NumpadDecimal: 0x6e,
  NumpadDivide: 0x6f,
};

const table: Record<string, number> = { ...named };

for (let c = 0; c < 26; c++) {
  table[`Key${String.fromCharCode(65 + c)}`] = 0x41 + c;
}
for (let d = 0; d <= 9; d++) {
  table[`Digit${d}`] = 0x30 + d;
  table[`Numpad${d}`] = 0x60 + d;
}
for (let f = 1; f <= 24; f++) {
  table[`F${f}`] = 0x6f + f;
}

/** Virtual-key code for a physical key, or 0 when the key is not forwarded. */
export function virtualKey(code: string): number {
  return table[code] ?? 0;
}
