// Keyboard handling and its two bits of UI: the `?` overlay listing every
// shortcut, and the slim hint bar along the bottom. The map itself is data
// in shortcuts.js.
import { h } from './dom.js';
import { prefs } from './prefs.js';
import { SHORTCUTS, hintGroups, keyFor, keyMap, shortcutAction } from './shortcuts.js';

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
// is true while another overlay owns the keyboard.
export function initKeys(actions, { blocked = () => false } = {}) {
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
    h('p', { class: 'help-note' }, 'In the change list, click selects one change and shift-click extends to a range; older immutable changes are under "Immutable history" at its end. To comment, click a line number (drag or shift-click for several lines); in the editor Ctrl+Enter saves and Esc cancels. Shortcuts are off while typing in a box.'),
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
