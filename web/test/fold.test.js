import test from 'node:test';
import assert from 'node:assert/strict';
import { PAGE, immutableDepth, foldRow } from '../js/fold.js';

test('nothing is requested until the fold is opened', () => {
  assert.equal(immutableDepth('', false, 1), 0);
  assert.equal(immutableDepth('', false, 4), 0);
  assert.equal(immutableDepth('', true, 1), PAGE);
  assert.equal(immutableDepth('', true, 3), 3 * PAGE);
  assert.equal(immutableDepth('', true, 0), PAGE, 'an open fold shows at least one page');
});

test('a typed revset is listed as typed: no immutable history added', () => {
  assert.equal(immutableDepth('mine()', true, 2), 0);
  assert.equal(foldRow('mine()', { depth: 0, available: true, more: true }, true, false), null);
});

test('no fold row when the repo has nothing more to show', () => {
  assert.equal(foldRow('', { depth: 0, available: false, more: false }, false, false), null);
  assert.equal(foldRow('', { depth: 50, available: false, more: false }, true, false), null, 'even if the fold was left open');
  assert.equal(foldRow('', null, true, false), null);
  assert.equal(foldRow('', undefined, false, false), null);
});

test('folded, open with more, open with everything listed', () => {
  assert.deepEqual(foldRow('', { depth: 0, available: true, more: true }, false, false), { expanded: false, more: false });
  assert.deepEqual(foldRow('', { depth: 50, available: true, more: true }, true, false), { expanded: true, more: true });
  assert.deepEqual(foldRow('', { depth: 100, available: true, more: false }, true, false), { expanded: true, more: false });
});

test('the fold reads as closed until its rows have actually been loaded', () => {
  // Preference says open, but this response was made without the parameter.
  assert.deepEqual(foldRow('', { depth: 0, available: true, more: true }, true, false), { expanded: false, more: false });
});

test('no further page once the list has hit its row cap', () => {
  assert.deepEqual(foldRow('', { depth: 500, available: true, more: true }, true, true), { expanded: true, more: false });
});
