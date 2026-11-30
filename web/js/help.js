// Keyboard handling and its two bits of UI: the `?` overlay listing every
// shortcut, and the slim hint bar along the bottom. The map itself is data
// in shortcuts.js.
import { h } from './dom.js';
import { prefs } from './prefs.js';
import { PAGE_KEYS_HELP, SHORTCUTS, hintGroups, keyFor, keyMap, pageKey, shortcutAction } from './shortcuts.js';

const KEY_NAMES = { Escape: 'Esc' };
const keyCap = (key) => h('kbd', {}, KEY_NAMES[key] || key);
// keyCaps renders alternatives as "j / k".
const keyCaps = (keys) => keys.flatMap((key, i) => (i ? [h('span', { class: 'or' }, '/'), keyCap(key)] : [keyCap(key)]));

// withKey appends "(k)" to a tooltip for the action's shortcut.
export function withKey(text, action) {
  const key = keyFor(action);
  return key ? `${text} (${KEY_NAMES[key] || key})` : text;
}

// initKeys installs the keydown handler and builds the overlay and hint
// bar. `actions` maps action names (shortcuts.js) to functions; `blocked()`
// is true while another overlay owns the keyboard. `scroller` is the
// element the paging keys scroll when the focus is on nothing (body).
export function initKeys(actions, { blocked = () => false, scroller = null } = {}) {
  const map = keyMap();
  const hintsEl = document.getElementById('hints');

  // ---- help overlay ----
  const showHints = h('input', { type: 'checkbox' });
  const table = h('table', { class: 'help-keys' },
    h('tbody', {}, SHORTCUTS.map((s) =>
      h('tr', {}, h('td', {}, s.keys.map(keyCap)), h('td', {}, s.label)))));
  const closeBtn = h('button', { type: 'button', class: 'close', 'aria-label': 'Close' }, '×');
  const box = h('div', { class: 'help', role: 'dialog', 'aria-label': 'Keyboard shortcuts' },
    h('div', { class: 'help-head' }, h('h2', {}, 'Keyboard shortcuts'), closeBtn),
    table,
    h('p', { class: 'help-note' }, PAGE_KEYS_HELP),
    h('p', { class: 'help-note' }, 'In the change list, click selects one change and shift-click extends to a range; older immutable changes are under "Immutable history" at its end. To comment, click a line number (drag or shift-click for several lines); in the editor Ctrl+Enter saves and Esc cancels. Ctrl+click (Cmd+click on a Mac) a name in the code to go to its definition and list its uses; holding Ctrl/Cmd over a name shows what is known about it. Shortcuts are off while typing in a box.'),
    h('label', { class: 'check' }, showHints, ' Show the shortcut hints along the bottom'));
  const overlay = h('div', { class: 'overlay', hidden: true }, box);
  document.body.append(overlay);

  let returnFocus = null;
  function openHelp() {
    returnFocus = document.activeElement;
    overlay.hidden = false;
    closeBtn.focus();
  }
  function closeHelp() {
    overlay.hidden = true;
    if (returnFocus && returnFocus.focus && returnFocus !== document.body) returnFocus.focus();
    returnFocus = null;
  }
  const toggleHelp = () => (overlay.hidden ? openHelp() : closeHelp());
  closeBtn.addEventListener('click', closeHelp);
  overlay.addEventListener('mousedown', (ev) => {
    if (ev.target === overlay) closeHelp();
  });

  // ---- hint bar ----
  function applyHints(on) {
    showHints.checked = on;
    hintsEl.hidden = !on;
  }
  showHints.addEventListener('change', () => {
    prefs.set('hints', showHints.checked ? '1' : '0');
    applyHints(showHints.checked);
  });
  const helpHint = h('button', { type: 'button', class: 'hint help-hint', title: 'Show all keyboard shortcuts (?)' }, keyCap('?'), ' all shortcuts');
  helpHint.addEventListener('click', toggleHelp);
  // The list wraps and clips: hints that do not fit fall off the right end,
  // lowest priority first. The `?` hint is outside the list, so it stays.
  hintsEl.replaceChildren(
    h('div', { class: 'hint-list' }, hintGroups().map((g) =>
      h('span', { class: 'hint' }, keyCaps(g.keys), ' ' + g.hint))),
    helpHint);
  applyHints(prefs.get('hints', '1') !== '0');

  // Paging keys with the focus on nothing: scroll the code. Anything that
  // has the focus — a box, a button, the finder, a dialog, the symbol
  // list, the review drawer — keeps its keys; so does an open overlay.
  document.addEventListener('keydown', (ev) => {
    if (!scroller || ev.defaultPrevented) return;
    const t = ev.target;
    if (t !== document.body && t !== document.documentElement && t !== null) return;
    const move = pageKey(ev);
    if (!move || !overlay.hidden || blocked() || document.querySelector('.overlay:not([hidden])')) return;
    ev.preventDefault();
    const page = Math.max(40, scroller.clientHeight * 0.875 - 40); // keep a little in view, as browsers do
    if (move.to === 'bottom') toBottom();
    else if (move.to) scroller.scrollTop = 0;
    else scroller.scrollTop += move.page ? move.page * page : move.line * 40;
  });

  // toBottom is End. Files below load and grow after the scroll (the diff
  // fetches rows as sections come near the viewport), so one jump to the
  // bottom lands short of it: keep pinning to the bottom for up to a
  // second while the content grows — until the reader does anything.
  function toBottom() {
    scroller.scrollTop = scroller.scrollHeight;
    const until = performance.now() + 1000;
    let stopped = false;
    const inputs = ['wheel', 'touchstart', 'pointerdown', 'keydown'];
    const stop = () => {
      stopped = true;
      for (const type of inputs) window.removeEventListener(type, stop, true);
    };
    // Registered after this keydown has passed: its own event cannot stop it.
    setTimeout(() => {
      if (!stopped) for (const type of inputs) window.addEventListener(type, stop, { capture: true, passive: true });
    }, 0);
    const pin = () => {
      if (stopped) return;
      if (performance.now() > until) return stop();
      const bottom = scroller.scrollHeight - scroller.clientHeight;
      if (scroller.scrollTop < bottom - 1) scroller.scrollTop = bottom;
      requestAnimationFrame(pin);
    };
    requestAnimationFrame(pin);
  }

  document.addEventListener('keydown', (ev) => {
    const action = shortcutAction(ev, map);
    if (!action) return;
    if (!overlay.hidden) {
      // Only closing works while the help is up.
      if (action === 'help' || action === 'escape') {
        ev.preventDefault();
        closeHelp();
      }
      return;
    }
    if (blocked()) return;
    const run = action === 'help' ? openHelp : actions[action];
    if (!run) return;
    ev.preventDefault();
    run();
  });

  return { toggleHelp, isOpen: () => !overlay.hidden };
}
