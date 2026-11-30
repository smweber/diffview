import test from 'node:test';
import assert from 'node:assert/strict';
import { isName, wordAt, firstWord, occurrences, markParts, groupByFile, jumpTarget, navTarget, shortPath } from '../js/symbols.js';

test('isName: word characters in any script, not numbers alone', () => {
  for (const ok of ['retry', '_x', 'x1', 'münze', '变量', 'Handler7_7', 'a'.repeat(100)]) assert.equal(isName(ok), true, ok);
  for (const bad of ['', '123', '_', '__1', 'a-b', 'a.b', 'a b', 'valid?', '.*', 'a'.repeat(101), null, 42]) assert.equal(isName(bad), false, String(bad));
});

test('wordAt: the name at or just before an index', () => {
  const line = '  total := münze(retry_count) + x.y // 😀 done';
  const at = (sub, d = 0) => line.indexOf(sub) + d;
  assert.deepEqual(wordAt(line, at('total')), { word: 'total', start: 2, end: 7 });
  assert.deepEqual(wordAt(line, at('total', 3)), { word: 'total', start: 2, end: 7 });
  assert.deepEqual(wordAt(line, at('total', 5)), { word: 'total', start: 2, end: 7 }, 'just past the name');
  assert.equal(wordAt(line, at(':=', 1)), null);
  assert.equal(wordAt(line, 0), null);
  assert.deepEqual(wordAt(line, at('münze', 2)), { word: 'münze', start: at('münze'), end: at('münze') + 5 });
  assert.deepEqual(wordAt(line, at('retry_count', 6)).word, 'retry_count');
  assert.equal(wordAt(line, at('x.y')).word, 'x');
  assert.equal(wordAt(line, at('x.y', 2)).word, 'y');
  assert.equal(wordAt(line, at('😀', 1)), null, 'inside a surrogate pair');
  assert.deepEqual(wordAt(line, line.length), { word: 'done', start: line.length - 4, end: line.length });
  assert.equal(wordAt('x = 42', 5), null, 'a number is not a name');
  assert.equal(wordAt('', 0), null);
  assert.equal(wordAt('abc', 4), null);
  assert.equal(wordAt('abc', -1), null);
  assert.equal(wordAt('abc', 1.5), null);
});

test('wordAt: letters outside the BMP are word characters', () => {
  const line = 'let 𝑥𝑦 = 1'; // mathematical italic letters, two code units each
  assert.deepEqual(wordAt(line, 4), { word: '𝑥𝑦', start: 4, end: 8 });
  assert.deepEqual(wordAt(line, 5), { word: '𝑥𝑦', start: 4, end: 8 }, 'between the halves of the first letter');
  assert.deepEqual(wordAt(line, 8), { word: '𝑥𝑦', start: 4, end: 8 });
});

test('firstWord: what a selection means', () => {
  const line = '  x = retry(42, münze)';
  assert.equal(firstWord(line, 0, 3).word, 'x');
  assert.equal(firstWord(line, line.indexOf('retry'), line.indexOf('retry') + 5).word, 'retry');
  assert.equal(firstWord(line, line.indexOf('(42'), line.length).word, 'münze', 'numbers are skipped');
  assert.equal(firstWord(line, line.indexOf('try'), line.indexOf('try') + 1).word, 'retry', 'part of a name means the name');
  assert.equal(firstWord(line, 3, 5), null, 'only punctuation selected');
  assert.equal(firstWord(line, 7, 7).word, 'retry', 'a caret');
  assert.equal(firstWord(line, 5, 5), null);
});

test('occurrences and markParts: whole words only', () => {
  assert.deepEqual(occurrences('retry(retry_count, retry)', 'retry'), [0, 19]);
  assert.deepEqual(occurrences('a.retry.b retry', 'retry'), [2, 10]);
  assert.deepEqual(occurrences('retrying xretry', 'retry'), []);
  assert.deepEqual(occurrences('münze münzen (münze)', 'münze'), [0, 14]);
  assert.deepEqual(occurrences('aaa aa', 'aa'), [4]);
  assert.deepEqual(occurrences('𝑥x x', 'x'), [4], 'a letter outside the BMP before it is a word character');
  assert.deepEqual(occurrences('x', ''), []);
  assert.deepEqual(markParts('a = retry(retry_n) // retry', 'retry'), [
    { text: 'a = ', mark: false }, { text: 'retry', mark: true }, { text: '(retry_n) // ', mark: false }, { text: 'retry', mark: true },
  ]);
  assert.deepEqual(markParts('nothing here', 'retry'), [{ text: 'nothing here', mark: false }]);
  assert.deepEqual(markParts('', 'retry'), []);
});

test('groupByFile keeps the ranking', () => {
  const items = [
    { path: 'b.go', line: 3 }, { path: 'a.go', line: 9 }, { path: 'b.go', line: 7 },
    { path: '/usr/lib/go/x.go', line: 1, external: true }, { path: 'a.go', line: 1 },
  ];
  const groups = groupByFile(items);
  assert.deepEqual(groups.map((g) => [g.path, g.external, g.items.map((i) => i.line)]), [
    ['b.go', false, [3, 7]], ['a.go', false, [9, 1]], ['/usr/lib/go/x.go', true, [1]],
  ]);
  assert.deepEqual(groupByFile([]), []);
});

test('jumpTarget: exactly one openable definition, and not the line asked from', () => {
  const origin = { path: 'a.go', line: 5 };
  assert.deepEqual(jumpTarget([{ path: 'b.go', line: 2 }], origin), { path: 'b.go', line: 2 });
  assert.deepEqual(jumpTarget([{ path: 'a.go', line: 9 }], origin), { path: 'a.go', line: 9 }, 'elsewhere in the same file');
  assert.equal(jumpTarget([{ path: 'a.go', line: 5 }], origin), null, 'already there');
  assert.equal(jumpTarget([{ path: 'b.go', line: 2 }, { path: 'c.go', line: 1 }], origin), null, 'ambiguous');
  assert.equal(jumpTarget([{ path: '/usr/x.go', line: 2, external: true }], origin), null, 'cannot be opened');
  assert.equal(jumpTarget([], origin), null);
  // Weak definitions (fields, grouped members, locals) give way to a strong one.
  const func = { path: 'cart.go', line: 12 };
  const field = { path: 'cart.go', line: 7, weak: true };
  assert.deepEqual(jumpTarget([func, field], origin), func, 'one strong, one weak');
  assert.equal(jumpTarget([func, { path: 'd.go', line: 1 }, field], origin), null, 'two strong');
  assert.equal(jumpTarget([field], origin), null, 'a weak one alone only lists');
  assert.equal(jumpTarget([field, { path: 'e.go', line: 3, weak: true }], origin), null, 'two weak');
  assert.equal(jumpTarget(undefined, origin), null);
});

test('navTarget: lines the diff shows are shown in the diff', () => {
  const sel = {
    toCommit: 'new1',
    oldCommit: 'old1',
    files: [
      { path: 'mod.go', status: 'M' },
      { path: 'added.go', status: 'A' },
      { path: 'gone.go', status: 'D' },
      { path: 'new/name.go', oldPath: 'old/name.go', status: 'R' },
      { path: 'logo.bin', status: 'M', binary: true },
    ],
  };
  assert.deepEqual(navTarget({ rev: 'new1', path: 'mod.go' }, sel), { kind: 'diff', path: 'mod.go', side: 'new' });
  assert.deepEqual(navTarget({ rev: 'old1', path: 'mod.go' }, sel), { kind: 'diff', path: 'mod.go', side: 'old' });
  assert.deepEqual(navTarget({ rev: 'new1', path: 'added.go' }, sel), { kind: 'diff', path: 'added.go', side: 'new' });
  assert.deepEqual(navTarget({ rev: 'old1', path: 'added.go' }, sel), { kind: 'code', rev: 'old1', path: 'added.go' }, 'no old side');
  assert.deepEqual(navTarget({ rev: 'old1', path: 'gone.go' }, sel), { kind: 'diff', path: 'gone.go', side: 'old' });
  assert.deepEqual(navTarget({ rev: 'new1', path: 'gone.go' }, sel), { kind: 'code', rev: 'new1', path: 'gone.go' });
  assert.deepEqual(navTarget({ rev: 'new1', path: 'new/name.go' }, sel), { kind: 'diff', path: 'new/name.go', side: 'new' });
  assert.deepEqual(navTarget({ rev: 'old1', path: 'old/name.go' }, sel), { kind: 'diff', path: 'new/name.go', side: 'old' }, 'the diff is keyed by the new path');
  assert.deepEqual(navTarget({ rev: 'old1', path: 'new/name.go' }, sel), { kind: 'code', rev: 'old1', path: 'new/name.go' });
  assert.deepEqual(navTarget({ rev: 'new1', path: 'other.go' }, sel), { kind: 'code', rev: 'new1', path: 'other.go' }, 'unchanged file');
  assert.deepEqual(navTarget({ rev: 'zzz', path: 'mod.go' }, sel), { kind: 'code', rev: 'zzz', path: 'mod.go' }, 'another revision');
  assert.deepEqual(navTarget({ rev: 'new1', path: 'logo.bin' }, sel), { kind: 'code', rev: 'new1', path: 'logo.bin' });
  assert.deepEqual(navTarget({ rev: 'x', path: 'mod.go' }, { toCommit: 'new1', oldCommit: null, files: sel.files }), { kind: 'code', rev: 'x', path: 'mod.go' });
});

test('shortPath cuts at the left', () => {
  assert.equal(shortPath('a/b.go'), 'a/b.go');
  const long = '/home/someone/go/pkg/mod/github.com/example/project@v1.2.3/internal/deep/file.go';
  const cut = shortPath(long, 40);
  assert.ok(cut.length <= 40 && cut.startsWith('…') && cut.endsWith('/file.go'), cut);
});
