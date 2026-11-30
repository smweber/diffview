import test from 'node:test';
import assert from 'node:assert/strict';
import { relativeAge, firstLine, shortChangeId, changeRef } from '../js/format.js';
import { isViewed, setViewed, viewedKey, viewedState } from '../js/viewed.js';
import { SHORTCUTS, keyMap, hintGroups, keyFor, isTypingTarget, shortcutAction, pageKey, PAGE_KEYS_HELP } from '../js/shortcuts.js';
import { changeBlocks, gapContaining } from '../js/collapse.js';

test('relativeAge picks the largest fitting unit', () => {
  const now = Date.parse('2025-06-15T12:00:00Z');
  const ago = (s) => relativeAge(new Date(now - s * 1000).toISOString(), now);
  assert.equal(ago(5), 'just now');
  assert.equal(ago(50), '1m ago');
  assert.equal(ago(5 * 60), '5m ago');
  assert.equal(ago(3 * 3600 + 100), '3h ago');
  assert.equal(ago(2 * 86400), '2d ago');
  assert.equal(ago(15 * 86400), '2w ago');
  assert.equal(ago(70 * 86400), '2mo ago');
  assert.equal(ago(800 * 86400), '2y ago');
  assert.equal(ago(-600), 'just now'); // clock skew: never negative
  assert.equal(relativeAge('not a date', now), '');
  assert.equal(relativeAge('2025-06-15T14:00:00+02:00', now), 'just now');
});

test('firstLine and shortChangeId', () => {
  assert.equal(firstLine('subject\n\nbody'), 'subject');
  assert.equal(firstLine(''), '');
  assert.deepEqual(shortChangeId({ changeId: 'kkmpptxzrspxabcd', changePrefix: 'kk' }), { prefix: 'kk', rest: 'mpptxz' });
  assert.deepEqual(shortChangeId({ changeId: 'kkmpptxzrspxabcd', changePrefix: 'kkmpptxzrs' }), { prefix: 'kkmpptxzrs', rest: '' });
});

test('a viewed mark holds only while the sig matches', () => {
  const sel = { from: 'a', to: 'b' };
  const R = '/repo/one';
  const store = {};
  assert.equal(isViewed(store, R, sel, 'x.go', 's1'), false);
  setViewed(store, R, sel, 'x.go', 's1', true);
  assert.equal(isViewed(store, R, sel, 'x.go', 's1'), true);
  assert.equal(isViewed(store, R, sel, 'x.go', 's2'), false, 'diff changed');
  assert.equal(isViewed(store, R, sel, 'y.go', 's1'), false, 'other path');
  assert.equal(isViewed(store, R, { from: 'b', to: 'b' }, 'x.go', 's1'), false, 'other selection');
  assert.equal(isViewed(store, '/repo/two', sel, 'x.go', 's1'), false, 'other repo on the same port');
  setViewed(store, R, sel, 'x.go', 's1', false);
  assert.deepEqual(store, {});
  assert.equal(isViewed({ [viewedKey(R, sel, 'x.go')]: undefined }, R, sel, 'x.go', undefined), false);
});

test('the viewed store drops its oldest marks beyond the cap', () => {
  const sel = { from: 'a', to: 'a' };
  const store = {};
  for (let i = 0; i < 5; i++) setViewed(store, 'r', sel, `f${i}`, 's', true, 3);
  assert.deepEqual(Object.keys(store), [2, 3, 4].map((i) => viewedKey('r', sel, `f${i}`)));
  setViewed(store, 'r', sel, 'f2', 's', true, 3); // re-marking makes it the newest
  setViewed(store, 'r', sel, 'f9', 's', true, 3);
  assert.deepEqual(Object.keys(store), ['f4', 'f2', 'f9'].map((p) => viewedKey('r', sel, p)));
});

test('every shortcut key is bound once and the required keys exist', () => {
  const keys = SHORTCUTS.flatMap((s) => s.keys);
  assert.equal(new Set(keys).size, keys.length, 'duplicate key');
  const map = keyMap();
  for (const key of ['j', 'k', 'n', 'p', 'e', 'x', '[', ']', 'u', 's', 'w', 'b', 'r', 't', 'v', '?']) {
    assert.ok(map[key], `no action for ${key}`);
  }
  assert.equal(keyFor('reload'), 'r');
  assert.equal(keyFor('nope'), null);
});

test('pageKey: the paging keys, plain, and nothing else', () => {
  const k = (key, mods = {}) => pageKey({ key, ...mods });
  assert.deepEqual(k('PageDown'), { page: 1 });
  assert.deepEqual(k('PageUp'), { page: -1 });
  assert.deepEqual(k(' '), { page: 1 });
  assert.deepEqual(k(' ', { shiftKey: true }), { page: -1 }, 'Shift+Space pages up');
  assert.deepEqual(k('Home'), { to: 'top' });
  assert.deepEqual(k('End'), { to: 'bottom' });
  assert.deepEqual(k('ArrowDown'), { line: 1 });
  assert.deepEqual(k('ArrowUp'), { line: -1 });
  for (const key of ['j', 'Enter', 'Tab', 'Escape', 'ArrowLeft']) assert.equal(k(key), null, key);
  for (const mods of [{ ctrlKey: true }, { metaKey: true }, { altKey: true }, { shiftKey: true }, { isComposing: true }]) {
    assert.equal(k('PageDown', mods), null, JSON.stringify(mods));
  }
  assert.equal(pageKey(null), null);
  // None of them is a shortcut: inputs, buttons and lists keep them.
  const map = keyMap();
  for (const key of [' ', 'PageDown', 'PageUp', 'Home', 'End', 'ArrowDown', 'ArrowUp']) assert.equal(map[key], undefined, key);
  assert.ok(PAGE_KEYS_HELP.includes('Space') && PAGE_KEYS_HELP.includes('End'));
});

test('hint groups merge paired keys and keep priority order', () => {
  const hints = hintGroups();
  assert.deepEqual(hints[0], { keys: ['j', 'k'], hint: 'file' });
  assert.deepEqual(hints[1], { keys: ['n', 'p'], hint: 'hunk' });
  assert.deepEqual(hints[2], { keys: ['[', ']'], hint: 'change' });
  assert.deepEqual(hints.slice(3, 5).map((x) => x.hint), ['find file', 'viewed']);
  assert.ok(!hints.some((x) => x.keys.includes('?')), 'the ? hint is drawn separately');
});

test('shortcuts stay out of the way while typing or with modifiers', () => {
  const input = { tagName: 'INPUT', type: 'text' };
  assert.equal(isTypingTarget(input), true);
  assert.equal(isTypingTarget({ tagName: 'input', type: 'search' }), true);
  assert.equal(isTypingTarget({ tagName: 'INPUT' }), true);
  assert.equal(isTypingTarget({ tagName: 'TEXTAREA' }), true);
  assert.equal(isTypingTarget({ tagName: 'SELECT' }), true);
  assert.equal(isTypingTarget({ tagName: 'DIV', isContentEditable: true }), true);
  assert.equal(isTypingTarget({ tagName: 'INPUT', type: 'checkbox' }), false);
  assert.equal(isTypingTarget({ tagName: 'BUTTON' }), false);
  assert.equal(isTypingTarget(null), false);

  const body = { tagName: 'BODY' };
  assert.equal(shortcutAction({ key: 'j', target: body }), 'nextFile');
  assert.equal(shortcutAction({ key: 'j', target: input }), null);
  assert.equal(shortcutAction({ key: 'r', target: body, ctrlKey: true }), null);
  assert.equal(shortcutAction({ key: 'r', target: body, metaKey: true }), null);
  assert.equal(shortcutAction({ key: 't', target: body, altKey: true }), null);
  assert.equal(shortcutAction({ key: 'w', target: body, ctrlKey: true }), null);
  assert.equal(shortcutAction({ key: '?', target: body, shiftKey: true }), 'help');
  assert.equal(shortcutAction({ key: 'J', target: body, shiftKey: true }), null);
  assert.equal(shortcutAction({ key: 'q', target: body }), null);
});

test('changeBlocks finds runs of changed rows', () => {
  const t = ['eq', 'del', 'add', 'eq', 'eq', 'add', 'eq', 'del'];
  assert.deepEqual(changeBlocks(t), [{ start: 1, end: 3 }, { start: 5, end: 6 }, { start: 7, end: 8 }]);
  assert.deepEqual(changeBlocks(['eq', 'eq']), []);
  assert.deepEqual(changeBlocks(['add']), [{ start: 0, end: 1 }]);
});

test('gapContaining finds the gap hiding a row', () => {
  const gaps = [{ start: 0, end: 5 }, { start: 10, end: 20 }];
  assert.equal(gapContaining(gaps, 4), gaps[0]);
  assert.equal(gapContaining(gaps, 5), null);
  assert.equal(gapContaining(gaps, 10), gaps[1]);
  assert.equal(gapContaining([], 3), null);
});

test('punctuation shortcuts work on layouts that type them with AltGr or Option', () => {
  const body = { tagName: 'BODY' };
  const altGraph = { getModifierState: (name) => name === 'AltGraph' };
  // German / Nordic layouts on Windows: AltGr reports as Ctrl+Alt.
  assert.equal(shortcutAction({ key: '[', target: body, ctrlKey: true, altKey: true, ...altGraph }), 'olderChange');
  assert.equal(shortcutAction({ key: ']', target: body, ctrlKey: true, altKey: true }), 'newerChange');
  // Linux: AltGraph alone.
  assert.equal(shortcutAction({ key: '[', target: body, ...altGraph }), 'olderChange');
  // macOS Option.
  assert.equal(shortcutAction({ key: ']', target: body, altKey: true }), 'newerChange');
  assert.equal(shortcutAction({ key: '?', target: body, altKey: true, shiftKey: true }), 'help');
  // Letters with those modifiers still belong to the browser or the OS.
  assert.equal(shortcutAction({ key: 'r', target: body, ctrlKey: true, altKey: true }), null);
  assert.equal(shortcutAction({ key: 'e', target: body, ctrlKey: true, altKey: true, ...altGraph }), null);
  assert.equal(shortcutAction({ key: 't', target: body, altKey: true }), null);
  // Ctrl alone and Meta never are shortcuts, punctuation or not.
  assert.equal(shortcutAction({ key: '[', target: body, ctrlKey: true }), null);
  assert.equal(shortcutAction({ key: ']', target: body, metaKey: true }), null);
  assert.equal(shortcutAction({ key: '[', target: body, metaKey: true, altKey: true }), null);
  assert.equal(shortcutAction({ key: '[', target: { tagName: 'INPUT', type: 'text' }, altKey: true }), null);
});

test('changeRef names a divergent change by its commit', () => {
  assert.equal(changeRef({ changeId: 'kkmp', commitId: 'c0ffee', divergent: false }), 'kkmp');
  assert.equal(changeRef({ changeId: 'kkmp', commitId: 'c0ffee', divergent: true }), 'c0ffee');
  assert.equal(changeRef({ changeId: 'kkmp', commitId: 'c0ffee' }), 'kkmp');
});

test('viewedState tells a changed file from one never viewed', () => {
  const sel = { from: 'a', to: 'a' };
  const store = setViewed({}, '/r', sel, 'x.go', 's1', true);
  assert.equal(viewedState(store, '/r', sel, 'x.go', 's1'), 'viewed');
  assert.equal(viewedState(store, '/r', sel, 'x.go', 's2'), 'changed');
  assert.equal(viewedState(store, '/r', sel, 'y.go', 's1'), 'none');
  assert.equal(viewedState(store, '/other', sel, 'x.go', 's1'), 'none');
  assert.equal(viewedState(store, '/r', sel, 'x.go', ''), 'none');
});
