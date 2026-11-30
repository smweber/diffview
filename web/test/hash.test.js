import test from 'node:test';
import assert from 'node:assert/strict';
import { parseHash, formatHash, sameSelection } from '../js/hash.js';

const EMPTY = { from: null, to: null, open: null, rev: null, file: null, side: null, line: null, log: null };

test('an empty hash is an empty route', () => {
  assert.deepEqual(parseHash(''), EMPTY);
  assert.deepEqual(parseHash('#'), EMPTY);
  assert.deepEqual(parseHash(undefined), EMPTY);
  assert.equal(formatHash(EMPTY), '');
});

test('a single change omits "to"', () => {
  const hash = formatHash({ ...EMPTY, from: 'abc', to: 'abc' });
  assert.equal(hash, '#from=abc');
  assert.deepEqual(parseHash(hash), { ...EMPTY, from: 'abc', to: 'abc' });
});

test('a full route round-trips', () => {
  const route = { from: 'kkmp', to: 'royx', open: null, rev: null, file: 'src/app space.gleam', side: 'old', line: 42, log: 'mine() | @' };
  const hash = formatHash(route);
  assert.equal(hash, '#from=kkmp&to=royx&file=src/app%20space.gleam&line=o42&log=mine()%20%7C%20%40');
  assert.deepEqual(parseHash(hash), route);
});

test('paths with awkward characters round-trip', () => {
  for (const path of ['a&b=c.txt', 'x#y.txt', '100%.txt', 'dir/ünï/cödé.txt', 'q?.txt', 'plus+minus.txt']) {
    const route = { ...EMPTY, from: 'a', to: 'a', open: path, side: 'new', line: 7 };
    assert.deepEqual(parseHash(formatHash(route)), route, path);
    const hash = formatHash(route);
    assert.equal((hash.match(/&/g) || []).length, 2, hash);
  }
});

test('only "to" selects that single change', () => {
  assert.deepEqual(parseHash('#to=abc'), { ...EMPTY, from: 'abc', to: 'abc' });
});

test('malformed input is ignored rather than thrown on', () => {
  assert.deepEqual(parseHash('#garbage'), EMPTY);
  assert.deepEqual(parseHash('#=x&&from'), EMPTY);
  assert.deepEqual(parseHash('#from=a&bogus=1&__proto__=x'), { ...EMPTY, from: 'a', to: 'a' });
  assert.deepEqual(parseHash('#from=a&from=b'), { ...EMPTY, from: 'a', to: 'a' });
  assert.equal(parseHash('#open=100%.txt').open, '100%.txt');
});

test('line needs a file and a valid form', () => {
  assert.equal(parseHash('#from=a&line=n5').line, null);
  for (const bad of ['5', 'x5', 'n0', 'n-1', 'n1e3', 'n', 'n12345678901']) {
    const r = parseHash('#from=a&file=f&line=' + bad);
    assert.deepEqual([r.side, r.line], [null, null], bad);
  }
  const r = parseHash('#from=a&file=f&line=n12');
  assert.deepEqual([r.side, r.line], ['new', 12]);
  assert.equal(formatHash({ ...EMPTY, from: 'a', line: 3, side: 'new' }), '#from=a');
});

test('sameSelection compares from/to with "to" defaulting to "from"', () => {
  assert.ok(sameSelection({ from: 'a', to: 'a' }, { from: 'a', to: null }));
  assert.ok(sameSelection({ from: null, to: null }, {}));
  assert.ok(!sameSelection({ from: 'a', to: 'b' }, { from: 'a', to: 'a' }));
  assert.ok(!sameSelection({ from: 'a', to: 'a' }, {}));
});

test('rev: the commit an opened file is shown at', () => {
  const route = parseHash('#from=abc&open=src/a.go&rev=0123abcd&line=n7');
  assert.equal(route.open, 'src/a.go');
  assert.equal(route.rev, '0123abcd');
  assert.equal(route.line, 7);
  assert.equal(formatHash(route), '#from=abc&open=src/a.go&rev=0123abcd&line=n7');
  // Only with an opened file, and only an id.
  assert.equal(parseHash('#from=abc&rev=0123abcd').rev, null);
  assert.equal(parseHash('#from=abc&open=a.go&rev=all()').rev, null);
  assert.equal(parseHash('#from=abc&open=a.go&rev=--help').rev, null);
  assert.equal(formatHash({ from: 'abc', rev: '0123abcd' }), '#from=abc');
});
