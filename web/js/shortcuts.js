// The keyboard map, as data: the key handler, the help overlay and the hint
// bar all read it, so they cannot drift apart. No DOM in here.
//
// keys: what KeyboardEvent.key must be. action: the name main.js binds.
// hint: short label for the bottom hint bar (only the most useful have one;
// entries sharing a `group` are shown as one hint, e.g. "j/k file").

export const SHORTCUTS = [
  { keys: ['j'], action: 'nextFile', label: 'Next file', group: 'file', hint: 'file' },
  { keys: ['k'], action: 'prevFile', label: 'Previous file', group: 'file' },
  { keys: ['n'], action: 'nextHunk', label: 'Next change block (hunk)', group: 'hunk', hint: 'hunk' },
  { keys: ['p'], action: 'prevHunk', label: 'Previous change block (hunk)', group: 'hunk' },
  { keys: ['['], action: 'olderChange', label: 'Select the previous (older) change', group: 'change', hint: 'change' },
  { keys: [']'], action: 'newerChange', label: 'Select the next (newer) change', group: 'change' },
  { keys: ['t'], action: 'finder', label: 'Find a file', hint: 'find file' },
  { keys: ['v'], action: 'viewed', label: 'Mark the current file viewed (and collapse it)', hint: 'viewed' },
  { keys: ['x'], action: 'collapse', label: 'Collapse or expand the current file', hint: 'collapse' },
  { keys: ['e'], action: 'expand', label: 'Show the whole current file / changes only', hint: 'whole file' },
  { keys: ['d'], action: 'definition', label: 'Go to the definition of the selected name, or the one under the pointer, and list where it is used (also: Ctrl/Cmd+click a name)', hint: 'definition' },
  { keys: ['c'], action: 'comment', label: 'Comment on the line under the pointer, or on the last line of the current hunk', hint: 'comment' },
  { keys: ['m'], action: 'review', label: 'Show or hide the review panel (all comments, copy, finish)', hint: 'review' },
  { keys: ['u'], action: 'unified', label: 'Unified layout', group: 'layout', hint: 'unified / split' },
  { keys: ['s'], action: 'split', label: 'Split layout', group: 'layout' },
  { keys: ['w'], action: 'wrap', label: 'Toggle line wrapping', hint: 'wrap' },
  { keys: ['b'], action: 'sidebar', label: 'Toggle the sidebar', hint: 'sidebar' },
  { keys: ['r'], action: 'reload', label: 'Reload from the repository', hint: 'reload' },
  { keys: ['?'], action: 'help', label: 'Show or hide this help' },
  { keys: ['Escape'], action: 'escape', label: 'Close an overlay or the symbol panel; leave the file view' },
];

// The paging keys. They are not shortcuts (no action of ours, not in the
// map): the browser scrolls with them — but only the scroller that has the
// focus, and after Esc or a closed panel the focus is on <body>, which
// does not scroll (the code is in #main). pageKey says how such a key
// moves the code: {page: ±1}, {line: ±1} or {to: 'top' | 'bottom'}; null
// for any other key or with a modifier (Shift only for Shift+Space). The
// caller decides that the focus is where nothing else would use the key.
// For the `?` overlay: a line under the table (five key caps in a row of
// it would widen the key column for every other row).
export const PAGE_KEYS_HELP = 'PgUp / PgDn, Space / Shift+Space, Home / End and the arrow keys scroll the code, also when nothing has focus (after Esc).';

export function pageKey(ev) {
  if (!ev || ev.ctrlKey || ev.metaKey || ev.altKey || ev.isComposing) return null;
  if (ev.key === ' ') return { page: ev.shiftKey ? -1 : 1 };
  if (ev.shiftKey) return null;
  switch (ev.key) {
    case 'PageDown': return { page: 1 };
    case 'PageUp': return { page: -1 };
    case 'ArrowDown': return { line: 1 };
    case 'ArrowUp': return { line: -1 };
    case 'Home': return { to: 'top' };
    case 'End': return { to: 'bottom' };
  }
  return null;
}

// keyMap returns {key: action} for the handler.
export function keyMap(shortcuts = SHORTCUTS) {
  const map = {};
  for (const s of shortcuts) for (const key of s.keys) map[key] = s.action;
  return map;
}

// hintGroups returns the hint bar's entries in priority order:
// [{keys: ['j', 'k'], hint: 'file'}, ...].
export function hintGroups(shortcuts = SHORTCUTS) {
  const out = [];
  const byGroup = new Map();
  for (const s of shortcuts) {
    const existing = s.group && byGroup.get(s.group);
    if (existing) {
      existing.keys.push(...s.keys);
      continue;
    }
    if (!s.hint) continue;
    const entry = { keys: [...s.keys], hint: s.hint };
    if (s.group) byGroup.set(s.group, entry);
    out.push(entry);
  }
  return out;
}

// keyFor returns the first key bound to an action (for button tooltips).
export function keyFor(action, shortcuts = SHORTCUTS) {
  return shortcuts.find((s) => s.action === action)?.keys[0] ?? null;
}

// isTypingTarget says whether a keydown on this element is text entry, so
// single-letter shortcuts must stay out of the way. Checkboxes, radios and
// buttons are not text entry.
export function isTypingTarget(el) {
  if (!el || !el.tagName) return false;
  if (el.isContentEditable) return true;
  const tag = el.tagName.toUpperCase();
  if (tag === 'TEXTAREA' || tag === 'SELECT') return true;
  if (tag !== 'INPUT') return false;
  const type = (el.type || 'text').toLowerCase();
  return !['checkbox', 'radio', 'button', 'submit', 'reset', 'range', 'color', 'file', 'image'].includes(type);
}

// shortcutAction maps a keydown to an action name, or null when the event
// is not a shortcut: the user is typing, or a modifier is held.
//
// Modifiers need care. Ctrl alone and Meta always belong to the browser
// (Ctrl-R, Cmd-T, Ctrl-W). But on many keyboard layouts "[", "]" and "?"
// are typed with AltGr — reported as AltGraph, as Ctrl+Alt (Windows) — or
// with Option (macOS, reported as Alt). So Alt, with or without Ctrl, is
// accepted when what it produced is a punctuation key in the map; letters
// with Alt stay with the browser's menus.
export function shortcutAction(ev, map = keyMap()) {
  if (ev.metaKey || ev.isComposing) return null;
  if (isTypingTarget(ev.target)) return null;
  const altGr = Boolean(ev.getModifierState && ev.getModifierState('AltGraph'));
  if (ev.ctrlKey || ev.altKey) {
    const viaAlt = altGr || ev.altKey;
    const punctuation = typeof ev.key === 'string' && ev.key.length === 1 && !/[\p{L}\p{N}\s]/u.test(ev.key);
    if (!viaAlt || !punctuation) return null;
  }
  return map[ev.key] ?? null;
}
