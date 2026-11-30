import test from 'node:test';
import assert from 'node:assert/strict';
import { CLAIM_MS, MAX_DRAFTS, draftKey, draftsFor, dropDraft, heldBy, putDraft } from '../js/drafts.js';

const lineDraft = (over = {}) => {
  const d = { kind: 'line', from: 'kk', to: 'kk', path: 'src/a.go', side: 'new', line: 3, endLine: 5, quote: ['a', 'b', 'c'], text: 'hm', ...over };
  return { ...d, key: draftKey(d) };
};

test('draftKey tells drafts apart by what they are on', () => {
  const base = lineDraft();
  assert.equal(base.key, 'line:kk..kk:new:3-5:src/a.go');
  const others = [
    lineDraft({ line: 4 }), lineDraft({ endLine: 6 }), lineDraft({ side: 'old' }), lineDraft({ path: 'src/b.go' }),
    lineDraft({ to: 'zz' }), lineDraft({ from: 'aa' }), lineDraft({ kind: 'file' }), lineDraft({ kind: 'edit', id: 'c1' }),
    lineDraft({ kind: 'review' }),
  ];
  const keys = new Set([base.key, ...others.map((d) => d.key)]);
  assert.equal(keys.size, others.length + 1);
  // The text is not part of the identity.
  assert.equal(lineDraft({ text: 'something else' }).key, base.key);
  assert.equal(draftKey({ kind: 'edit', id: 'c9' }), 'edit:c9');
  assert.equal(draftKey({ kind: 'review' }), 'review');
  assert.equal(draftKey({ kind: 'file', to: 'kk', path: 'a b/c.go' }), 'file:kk:a b/c.go');
});

test('a draft round-trips through the store, per repo', () => {
  const store = {};
  const d = lineDraft({ text: 'unsaved\ntext' });
  putDraft(store, '/repo/one', d, 1000);
  putDraft(store, '/repo/two', lineDraft({ text: 'other repo' }), 1001);
  // What localStorage would hold.
  const reloaded = JSON.parse(JSON.stringify(store));
  const got = draftsFor(reloaded, '/repo/one');
  assert.equal(got.length, 1);
  assert.deepEqual(got[0], { ...d, ts: 1000 });
  assert.equal(draftsFor(reloaded, '/repo/two')[0].text, 'other repo');
  assert.deepEqual(draftsFor(reloaded, '/repo'), []); // a prefix of a root is another repo
  assert.deepEqual(draftsFor(reloaded, '/repo/three'), []);
});

test('typing replaces the draft; emptying or dropping removes it', () => {
  const store = {};
  putDraft(store, '/r', lineDraft({ text: 'a' }), 1);
  putDraft(store, '/r', lineDraft({ text: 'ab' }), 2);
  assert.deepEqual(draftsFor(store, '/r').map((d) => [d.text, d.ts]), [['ab', 2]]);
  putDraft(store, '/r', lineDraft({ text: '  \n' }), 3);
  assert.deepEqual(draftsFor(store, '/r'), []);
  assert.deepEqual(store, {});
  putDraft(store, '/r', lineDraft({ text: 'x' }), 4);
  dropDraft(store, '/r', lineDraft().key);
  dropDraft(store, '/r', 'never there');
  assert.deepEqual(store, {});
});

test('drafts come back oldest first, and the oldest go when there are too many', () => {
  const store = {};
  putDraft(store, '/r', lineDraft({ line: 2, text: 'second' }), 20);
  putDraft(store, '/r', lineDraft({ line: 1, text: 'first' }), 10);
  putDraft(store, '/r', { kind: 'review', key: 'review', text: 'overall' }, 30);
  assert.deepEqual(draftsFor(store, '/r').map((d) => d.text), ['first', 'second', 'overall']);

  const many = {};
  for (let i = 0; i < MAX_DRAFTS + 7; i++) putDraft(many, '/r', lineDraft({ line: i + 1, endLine: i + 1, text: `t${i}` }), i);
  const kept = draftsFor(many, '/r');
  assert.equal(kept.length, MAX_DRAFTS);
  assert.equal(kept[0].text, 't7');
  assert.equal(kept[kept.length - 1].text, `t${MAX_DRAFTS + 6}`);
  // An explicit limit, for the test of the rule itself.
  const few = {};
  for (let i = 0; i < 5; i++) putDraft(few, '/r', lineDraft({ line: i + 1, text: `t${i}` }), i, 2);
  assert.deepEqual(draftsFor(few, '/r').map((d) => d.text), ['t3', 't4']);
});

test('a damaged store gives no drafts rather than an error', () => {
  assert.deepEqual(draftsFor(null, '/r'), []);
  assert.deepEqual(draftsFor({}, '/r'), []);
  const junk = { '/r\nline:x': null, '/r\nother': 'text', '/r\nnum': 7, '/r\nnokey': { text: 'x' }, '/r\nnotext': { key: 'k' }, '/r\nok': { key: 'ok', text: 'fine' } };
  assert.deepEqual(draftsFor(junk, '/r'), [{ key: 'ok', text: 'fine' }]);
});

test('a tab typing in a draft holds it; the claim lapses when it stops', () => {
  const store = {};
  const now = 1_000_000;
  putDraft(store, '/r', { ...lineDraft({ text: 'typing' }), owner: 'tab-1', seen: now }, now);
  const [stored] = draftsFor(store, '/r');
  // Another tab sees it held; the tab itself does not.
  assert.equal(heldBy(stored, 'tab-2', now + 100), 'tab-1');
  assert.equal(heldBy(stored, 'tab-1', now + 100), null);
  // Renewed every couple of seconds; without renewal (the tab closed, or
  // went to the background) it is free again after CLAIM_MS.
  assert.equal(heldBy(stored, 'tab-2', now + CLAIM_MS - 1), 'tab-1');
  assert.equal(heldBy(stored, 'tab-2', now + CLAIM_MS), null);
  // Leaving the editor gives it up at once.
  putDraft(store, '/r', { ...lineDraft({ text: 'typing' }), owner: null, seen: 0 }, now + 1);
  assert.equal(heldBy(draftsFor(store, '/r')[0], 'tab-2', now + 2), null);
  assert.equal(heldBy(null, 'tab-2'), null);
  assert.equal(heldBy({ key: 'k', text: '' }, 'tab-2'), null);
});

test('an empty draft is kept only while a tab is in it', () => {
  const store = {};
  // The claim has to be visible to other tabs before the first character.
  putDraft(store, '/r', { ...lineDraft({ text: '' }), owner: 'tab-1', seen: 5 }, 5);
  assert.equal(draftsFor(store, '/r').length, 1);
  assert.equal(heldBy(draftsFor(store, '/r')[0], 'tab-2', 6), 'tab-1');
  // The tab leaves without having typed: nothing is left behind.
  putDraft(store, '/r', { ...lineDraft({ text: '' }), owner: null, seen: 0 }, 7);
  assert.deepEqual(store, {});
});
