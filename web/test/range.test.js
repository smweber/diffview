import test from 'node:test';
import assert from 'node:assert/strict';
import { rangeBetween, step, selectionOf } from '../js/range.js';

// The fixture's shape, in `jj log` order:
//
//   wc      (parent tune)
//   merge   (parents tune, wip)
//   wip     (parent cfg)
//   cfg     (parent rework)
//   tune    (parent rework)
//   rework  (parent retry)
//   retry   (parent init)
//   init
const c = (id, ...parents) => ({ changeId: id, commitId: 'c-' + id, parents: parents.map((p) => 'c-' + p) });
const LOG = [
  c('wc', 'tune'),
  c('merge', 'tune', 'wip'),
  c('wip', 'cfg'),
  c('cfg', 'rework'),
  c('tune', 'rework'),
  c('rework', 'retry'),
  c('retry', 'init'),
  c('init', 'root'),
];

test('rangeBetween orders the ends oldest to newest', () => {
  assert.deepEqual(rangeBetween(LOG, 'wc', 'retry'), { from: 'retry', to: 'wc' });
  assert.deepEqual(rangeBetween(LOG, 'retry', 'wc'), { from: 'retry', to: 'wc' });
  assert.deepEqual(rangeBetween(LOG, 'tune', 'tune'), { from: 'tune', to: 'tune' });
});

test('rangeBetween proposes sibling ranges too; jj decides if they are valid', () => {
  assert.deepEqual(rangeBetween(LOG, 'cfg', 'tune'), { from: 'tune', to: 'cfg' });
});

test('rangeBetween needs both ends listed', () => {
  assert.equal(rangeBetween(LOG, 'wc', 'nope'), null);
  assert.equal(rangeBetween(LOG, 'nope', 'wc'), null);
  assert.equal(rangeBetween([], 'a', 'b'), null);
});

test('step older follows the first listed parent, not the next row', () => {
  assert.equal(step(LOG, { from: 'wc', to: 'wc' }, -1), 'tune'); // skips the side branch rows
  assert.equal(step(LOG, { from: 'cfg', to: 'cfg' }, -1), 'rework'); // not "tune", the next row
  assert.equal(step(LOG, { from: 'merge', to: 'merge' }, -1), 'tune');
  assert.equal(step(LOG, { from: 'init', to: 'init' }, -1), null);
});

test('step newer goes to the nearest listed child', () => {
  assert.equal(step(LOG, { from: 'tune', to: 'tune' }, 1), 'merge');
  assert.equal(step(LOG, { from: 'rework', to: 'rework' }, 1), 'tune');
  assert.equal(step(LOG, { from: 'cfg', to: 'cfg' }, 1), 'wip');
  assert.equal(step(LOG, { from: 'wc', to: 'wc' }, 1), null);
});

test('step leaves a range from the matching end', () => {
  const sel = { from: 'retry', to: 'tune' };
  assert.equal(step(LOG, sel, -1), 'init');
  assert.equal(step(LOG, sel, 1), 'merge');
});

test('step falls back to the neighbouring row when relatives are not listed', () => {
  const sparse = [c('top', 'hidden1'), c('mid', 'hidden2'), c('low', 'hidden3')];
  assert.equal(step(sparse, { from: 'top', to: 'top' }, -1), 'mid');
  assert.equal(step(sparse, { from: 'low', to: 'low' }, 1), 'mid');
  assert.equal(step(sparse, { from: 'low', to: 'low' }, -1), null);
  assert.equal(step(sparse, { from: 'top', to: 'top' }, 1), null);
});

test('step starts at the top when the selection is not in the list', () => {
  assert.equal(step(LOG, { from: 'gone', to: 'gone' }, -1), 'wc');
  assert.equal(step([], { from: 'a', to: 'a' }, 1), null);
});

test('selectionOf reads the ends of a newest-first list', () => {
  assert.deepEqual(selectionOf([{ changeId: 'new' }, { changeId: 'mid' }, { changeId: 'old' }]), { from: 'old', to: 'new' });
  assert.deepEqual(selectionOf([{ changeId: 'one' }]), { from: 'one', to: 'one' });
  assert.equal(selectionOf([]), null);
});

// Two visible commits share change id "dv": jj rejects the bare id, so each
// is named by its commit id everywhere a selection end appears.
test('divergent changes are named by commit id', () => {
  const d = (commit, ...parents) => ({ changeId: 'dv', commitId: commit, divergent: true, parents });
  const log = [d('c-dv1', 'c-base'), c('top', 'dv2x'), d('c-dv2', 'c-base'), c('base', 'root')];
  log[1].parents = ['c-dv2'];
  assert.deepEqual(rangeBetween(log, 'base', 'c-dv1'), { from: 'base', to: 'c-dv1' });
  assert.deepEqual(rangeBetween(log, 'c-dv2', 'top'), { from: 'c-dv2', to: 'top' });
  assert.equal(rangeBetween(log, 'dv', 'base'), null, 'the bare change id names neither');
  assert.equal(step(log, { from: 'base', to: 'base' }, 1), 'c-dv2');
  assert.equal(step(log, { from: 'top', to: 'top' }, -1), 'c-dv2');
  assert.equal(step(log, { from: 'c-dv1', to: 'c-dv1' }, -1), 'base');
  assert.equal(step(log, { from: 'c-dv2', to: 'c-dv2' }, 1), 'top');
  assert.deepEqual(selectionOf([log[1], log[2]]), { from: 'c-dv2', to: 'top' });
  assert.deepEqual(selectionOf([log[0]]), { from: 'c-dv1', to: 'c-dv1' });
});
