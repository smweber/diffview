import test from 'node:test';
import assert from 'node:assert/strict';
import { tokenize, wordDiff } from '../js/worddiff.js';

// marked('a [b] c', ...) style helper: wraps the changed ranges in brackets.
function mark(line, ranges) {
  let out = '';
  let at = 0;
  for (const [s, e] of ranges) {
    out += line.slice(at, s) + '[' + line.slice(s, e) + ']';
    at = e;
  }
  return out + line.slice(at);
}

function diff(a, b, min) {
  const d = wordDiff(a, b, min);
  return d && [mark(a, d.old), mark(b, d.new)];
}

test('tokenize splits words, whitespace and punctuation', () => {
  assert.deepEqual(
    tokenize('foo_bar(x1,  "é")').map((t) => t.text),
    ['foo_bar', '(', 'x1', ',', '  ', '"', 'é', '"', ')'],
  );
  const toks = tokenize('ab cd');
  assert.deepEqual(toks[2], { text: 'cd', start: 3, end: 5 });
  assert.deepEqual(tokenize(''), []);
});

test('identical lines have no changed ranges', () => {
  assert.deepEqual(wordDiff('same', 'same'), { old: [], new: [] });
});

test('a changed word is marked on both sides', () => {
  assert.deepEqual(diff('let total = count + 1;', 'let total = count + 2;'), [
    'let total = count + [1];',
    'let total = count + [2];',
  ]);
  assert.deepEqual(diff('return fooBar(x)', 'return fooBaz(x)'), ['return [fooBar](x)', 'return [fooBaz](x)']);
});

test('insertions mark only the new side', () => {
  assert.deepEqual(diff('call(a, b)', 'call(a, b, c)'), ['call(a, b)', 'call(a, b[, c])']);
});

test('deletions mark only the old side', () => {
  assert.deepEqual(diff('if (ready && armed) {', 'if (ready) {'), ['if (ready[ && armed]) {', 'if (ready) {']);
});

test('neighbouring changed words merge into one range', () => {
  assert.deepEqual(diff('const a = one two three;', 'const a = uno dos three;'), [
    'const a = [one two] three;',
    'const a = [uno dos] three;',
  ]);
});

test('indentation changes mark the whitespace', () => {
  assert.deepEqual(diff('  x = 1', '      x = 1'), ['[  ]x = 1', '[      ]x = 1']);
});

test('lines with little in common are not word-diffed', () => {
  assert.equal(wordDiff('import os', 'def handler(event, context):'), null);
  assert.equal(wordDiff('alpha beta gamma', 'delta epsilon zeta'), null);
  // Shared punctuation alone is not enough.
  assert.equal(wordDiff('foo(bar);', 'qux(zip);'), null);
});

test('the similarity threshold is adjustable', () => {
  assert.notEqual(wordDiff('foo(bar);', 'qux(zip);', 0), null);
});

test('one empty side is a whole-line change', () => {
  assert.equal(wordDiff('', 'something new'), null);
  assert.equal(wordDiff('something old', ''), null);
});

test('very long lines are skipped rather than stalling', () => {
  const a = Array.from({ length: 800 }, (_, i) => 'w' + i).join(' ');
  const b = Array.from({ length: 800 }, (_, i) => 'v' + i).join(' ');
  assert.equal(wordDiff(a, b), null);
});

test('ranges are sorted, in bounds and non-overlapping', () => {
  const a = 'func (s *Server) handleDiff(w http.ResponseWriter, r *http.Request) {';
  const b = 'func (s *Server) handleDiffFile(rw http.ResponseWriter, req *http.Request) error {';
  const d = wordDiff(a, b);
  for (const [line, rs] of [[a, d.old], [b, d.new]]) {
    let at = 0;
    for (const [s, e] of rs) {
      assert.ok(s >= at && e > s && e <= line.length);
      at = e;
    }
  }
  assert.equal(mark(a, d.old), 'func (s *Server) [handleDiff]([w] http.ResponseWriter, [r] *http.Request) {');
});
