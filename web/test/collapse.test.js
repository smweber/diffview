import test from 'node:test';
import assert from 'node:assert/strict';
import { initialGaps, expandGap, segments, splitPairs, changePairs } from '../js/collapse.js';

// types('e5 a1 d2') -> five eq rows, one add, two dels.
function types(spec) {
  const names = { e: 'eq', a: 'add', d: 'del' };
  return spec.split(' ').flatMap((s) => Array(Number(s.slice(1))).fill(names[s[0]]));
}

test('initialGaps hides unchanged runs but keeps context around changes', () => {
  const t = types('e20 a1 e20 d1 e20');
  assert.deepEqual(initialGaps(t), [
    { start: 0, end: 17 },
    { start: 24, end: 38 },
    { start: 45, end: 62 },
  ]);
});

test('initialGaps leaves short runs visible', () => {
  // 9 eq between changes = 3 context + 3 hidden + 3 context: not worth a bar.
  assert.deepEqual(initialGaps(types('a1 e9 a1')), []);
  assert.deepEqual(initialGaps(types('a1 e10 a1')), [{ start: 4, end: 8 }]);
  // At the file edges only one side needs context.
  assert.deepEqual(initialGaps(types('e6 a1')), []);
  assert.deepEqual(initialGaps(types('e7 a1')), [{ start: 0, end: 4 }]);
  assert.deepEqual(initialGaps(types('a1 e7')), [{ start: 4, end: 8 }]);
});

test('initialGaps hides nothing when there is nothing to anchor context to', () => {
  assert.deepEqual(initialGaps([]), []);
  assert.deepEqual(initialGaps(types('e50')), []);
  assert.deepEqual(initialGaps(types('a50')), []);
  assert.deepEqual(initialGaps(types('d3 a3')), []);
});

test('initialGaps honours custom context and minimum', () => {
  assert.deepEqual(initialGaps(types('a1 e10 a1'), 0, 1), [{ start: 1, end: 11 }]);
  assert.deepEqual(initialGaps(types('a1 e10 a1'), 5, 1), []);
});

test('expandGap down reveals lines at the top of the gap', () => {
  assert.deepEqual(expandGap({ start: 10, end: 100 }, 'down'), {
    reveal: { start: 10, end: 30 },
    rest: { start: 30, end: 100 },
  });
});

test('expandGap up reveals lines at the bottom of the gap', () => {
  assert.deepEqual(expandGap({ start: 10, end: 100 }, 'up'), {
    reveal: { start: 80, end: 100 },
    rest: { start: 10, end: 80 },
  });
});

test('expandGap all, and a step that covers the whole gap, leave nothing', () => {
  assert.deepEqual(expandGap({ start: 10, end: 100 }, 'all'), { reveal: { start: 10, end: 100 }, rest: null });
  assert.deepEqual(expandGap({ start: 10, end: 30 }, 'up'), { reveal: { start: 10, end: 30 }, rest: null });
  assert.deepEqual(expandGap({ start: 10, end: 25 }, 'down'), { reveal: { start: 10, end: 25 }, rest: null });
  assert.deepEqual(expandGap({ start: 0, end: 9 }, 'down', 5), {
    reveal: { start: 0, end: 5 },
    rest: { start: 5, end: 9 },
  });
});

test('expandGap does not mutate its argument', () => {
  const gap = { start: 0, end: 50 };
  expandGap(gap, 'up');
  assert.deepEqual(gap, { start: 0, end: 50 });
});

test('segments interleaves visible runs and gaps', () => {
  const gaps = [{ start: 0, end: 5 }, { start: 8, end: 12 }];
  const segs = segments(15, gaps);
  assert.deepEqual(segs, [
    { start: 0, end: 5, gap: gaps[0] },
    { start: 5, end: 8 },
    { start: 8, end: 12, gap: gaps[1] },
    { start: 12, end: 15 },
  ]);
  assert.equal(segs[0].gap, gaps[0]);
  assert.deepEqual(segments(4, []), [{ start: 0, end: 4 }]);
  assert.deepEqual(segments(0, []), []);
  assert.deepEqual(segments(4, [{ start: 0, end: 4 }]).length, 1);
});

test('segments cover every row exactly once', () => {
  const t = types('e30 d2 a5 e11 a1 e40');
  const segs = segments(t.length, initialGaps(t));
  let at = 0;
  for (const s of segs) {
    assert.equal(s.start, at);
    assert.ok(s.end > s.start);
    if (s.gap) for (let i = s.start; i < s.end; i++) assert.equal(t[i], 'eq');
    at = s.end;
  }
  assert.equal(at, t.length);
});

test('splitPairs zips dels with the adds that follow', () => {
  assert.deepEqual(splitPairs(types('e1 d2 a3 e1')), [
    { left: 0, right: 0 },
    { left: 1, right: 3 },
    { left: 2, right: 4 },
    { left: null, right: 5 },
    { left: 6, right: 6 },
  ]);
  assert.deepEqual(splitPairs(types('d3 a1')), [
    { left: 0, right: 3 },
    { left: 1, right: null },
    { left: 2, right: null },
  ]);
  assert.deepEqual(splitPairs(types('a2')), [
    { left: null, right: 0 },
    { left: null, right: 1 },
  ]);
});

test('splitPairs treats an add followed by a del as separate blocks', () => {
  assert.deepEqual(splitPairs(['add', 'del', 'add']), [
    { left: null, right: 0 },
    { left: 1, right: 2 },
  ]);
});

test('splitPairs respects the requested range', () => {
  assert.deepEqual(splitPairs(types('e2 d1 a1 e2'), 1, 4), [
    { left: 1, right: 1 },
    { left: 2, right: 3 },
  ]);
});

test('changePairs lists only del/add rows that line up', () => {
  assert.deepEqual(changePairs(types('e1 d2 a3 e1 d1 e1 a1')), [
    [1, 3],
    [2, 4],
  ]);
  assert.deepEqual(changePairs(types('e3')), []);
});
