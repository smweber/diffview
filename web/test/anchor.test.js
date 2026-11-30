import test from 'node:test';
import assert from 'node:assert/strict';
import {
  MAX_QUOTE_LINE, MAX_QUOTE_LINES, cutLine, excerpt, groupComments, htmlText, lineLabel, locateUnique, makeQuote,
  placeDraft, selectionContext, sideCommit,
} from '../js/anchor.js';
import { uncover } from '../js/collapse.js';

// The selection on screen: one change "kk" whose commit is c2 and whose
// parent is p1.
const ctx = { repo: '/r', from: 'kk', to: 'kk', newCommit: 'c2', oldCommit: 'p1', changes: [] };
const comment = (over = {}) => ({
  id: 'x', kind: 'line', from: 'kk', to: 'kk', commit: 'c2', path: 'a.go', side: 'new',
  line: 3, endLine: 3, quote: ['c'], body: 'b', created: '2026-01-01T00:00:00Z', ...over,
});

test('htmlText undoes the server\'s highlighting', () => {
  assert.equal(htmlText('<span class="k">if</span> a &lt; b &amp;&amp; c &gt; d {'), 'if a < b && c > d {');
  assert.equal(htmlText('s := <span class="s">&#34;it&#39;s&#34;</span>'), 's := "it\'s"');
  assert.equal(htmlText('&#x1F600; &quot;q&quot; &apos;'), '\u{1F600} "q" \'');
  assert.equal(htmlText('&amp;lt; stays escaped once'), '&lt; stays escaped once');
  assert.equal(htmlText('&bogus; &#xZZ; & alone'), '&bogus; &#xZZ; & alone');
  assert.equal(htmlText('\tindented  <span class="c">// naïve ✓</span>'), '\tindented  // naïve ✓');
  assert.equal(htmlText(''), '');
  assert.equal(htmlText(undefined), '');
});

test('locateUnique: found only where the lines are exactly once', () => {
  const file = ['a', 'b', 'c', 'x', 'y', 'c', 'd', 'x', 'y', 'e'];
  assert.equal(locateUnique(file, ['b']), 2);
  assert.equal(locateUnique(file, ['c', 'd']), 6);
  assert.equal(locateUnique(file, ['y', 'e']), 9);
  assert.equal(locateUnique(file, ['a', 'b']), 1);
  // Twice in the file: no guess, however near one copy is to the old line.
  assert.equal(locateUnique(file, ['x', 'y']), 0);
  assert.equal(locateUnique(file, ['c']), 0);
  // ...unless a neighbouring line tells the copies apart.
  assert.equal(locateUnique(file, ['c', 'x']), 3);
  assert.equal(locateUnique(file, ['zzz']), 0);
  assert.equal(locateUnique(file, ['y', 'z']), 0);
  assert.equal(locateUnique(file, [...file, 'more']), 0);
  assert.equal(locateUnique(file, []), 0);
  assert.equal(locateUnique([], ['a']), 0);
  // Indentation is part of a line; overlapping copies are still two.
  assert.equal(locateUnique(['  a'], ['a']), 0);
  assert.equal(locateUnique(['}', '}', '}'], ['}', '}']), 0);
  assert.equal(locateUnique(['a', '', ''], ['', '']), 2);
});

test('quotes are cut like the server cuts them, and still found', () => {
  const long = 'é'.repeat(MAX_QUOTE_LINE + 40);
  const cut = cutLine(long);
  assert.equal(Array.from(cut).length, MAX_QUOTE_LINE);
  assert.ok(cut.endsWith('…'), 'a cut line shows that it was cut');
  assert.equal(cutLine('short'), 'short');
  assert.equal(cutLine('é'.repeat(MAX_QUOTE_LINE)), 'é'.repeat(MAX_QUOTE_LINE));
  assert.equal(cutLine(cut), cut);
  // Counted in characters, not UTF-16 units.
  const astral = '😀'.repeat(MAX_QUOTE_LINE + 5);
  assert.equal(Array.from(cutLine(astral)).length, MAX_QUOTE_LINE);
  assert.equal(cutLine('😀'.repeat(MAX_QUOTE_LINE)), '😀'.repeat(MAX_QUOTE_LINE));
  const file = ['a', long, 'c'];
  const quote = makeQuote(file, 2, 3);
  assert.deepEqual(quote, [cut, 'c']);
  assert.equal(locateUnique(['zero', ...file], quote), 3);
  // A range longer than the limit keeps its first lines only.
  const many = Array.from({ length: MAX_QUOTE_LINES + 50 }, (_, i) => `line ${i + 1}`);
  const first = makeQuote(many, 11, MAX_QUOTE_LINES + 40);
  assert.equal(first.length, MAX_QUOTE_LINES);
  assert.equal(first[0], 'line 11');
  assert.deepEqual(makeQuote(many, 5, 5), ['line 5']);
  assert.deepEqual(makeQuote(many, 500, 501), []);
  // A carriage return inside a line is part of the line.
  assert.deepEqual(makeQuote(['a\rb'], 1, 1), ['a\rb']);
});

test('selectionContext names both sides\' commits', () => {
  const diff = {
    repo: '/r', fromCommit: 'c5', toCommit: 'c9',
    changes: [
      { changeId: 'new', commitId: 'c9', parents: ['c5'], description: 'top\n\nbody' },
      { changeId: 'old', commitId: 'c5', parents: ['pb', 'pa'], description: '' },
    ],
  };
  const got = selectionContext(diff, { from: 'old', to: 'new' });
  assert.equal(got.newCommit, 'c9');
  assert.equal(got.fromCommit, 'c5');
  assert.equal(got.oldCommit, 'pa,pb'); // a merge: every parent, sorted
  assert.deepEqual(got.changes, [
    { changeId: 'new', commitId: 'c9', description: 'top' },
    { changeId: 'old', commitId: 'c5', description: '' },
  ]);
  assert.equal(sideCommit(got, 'new'), 'c9');
  assert.equal(sideCommit(got, 'old'), 'pa,pb');
  assert.equal(got.from, 'old');
  assert.equal(got.to, 'new');
});

// Saved comments are placed by the server; these are the rules for unsaved
// drafts, which only the page knows about.
const draft = (over = {}) => ({ key: 'k', text: 't', ...comment(), ...over });

test('placeDraft: a draft on the content on screen is exact', () => {
  assert.deepEqual(placeDraft(draft({ line: 3, endLine: 5 }), ctx, null), { status: 'exact', path: 'a.go', side: 'new', line: 3, endLine: 5 });
  // A range ending in the same change shows the same new side.
  assert.equal(placeDraft(draft({ from: 'aa' }), ctx, null).status, 'exact');
  assert.equal(placeDraft(draft(), { ...ctx, from: 'aa', oldCommit: 'p0' }, null).status, 'exact');
});

test('placeDraft: another selection', () => {
  assert.deepEqual(placeDraft(draft({ to: 'zz', from: 'zz', commit: 'c7' }), ctx, ['c']), { status: 'elsewhere', path: 'a.go', side: 'new', line: 0, endLine: 0 });
  assert.equal(placeDraft(draft(), { ...ctx, to: 'zz', newCommit: 'c8' }, ['c']).status, 'elsewhere');
});

test('placeDraft: after a rewrite, only a unique match of the quote', () => {
  const amended = draft({ commit: 'c1', line: 3, endLine: 4, quote: ['c', 'd'] });
  // The file's rows are not loaded yet.
  assert.equal(placeDraft(amended, ctx, null).status, 'pending');
  assert.equal(placeDraft(amended, ctx, undefined).status, 'pending');
  assert.deepEqual(placeDraft(amended, ctx, ['a', 'b', 'c', 'd']), { status: 'moved', path: 'a.go', side: 'new', line: 3, endLine: 4 });
  assert.deepEqual(placeDraft(amended, ctx, ['n', 'n', 'n', 'a', 'b', 'c', 'd', 'e']).line, 6);
  // Two copies: the draft is not put on either.
  assert.deepEqual(placeDraft(amended, ctx, ['c', 'd', 'x', 'x', 'c', 'd']), { status: 'outdated', path: 'a.go', side: 'new', line: 0, endLine: 0 });
  // Edited, or the file is empty now.
  assert.equal(placeDraft(amended, ctx, ['a', 'b', 'c', 'D']).status, 'outdated');
  assert.equal(placeDraft(amended, ctx, []).status, 'outdated');
  // A quote cut to its first lines cannot vouch for the whole range.
  const lines = Array.from({ length: 300 }, (_, i) => `line ${i + 1}`);
  const cut = draft({ commit: 'c1', line: 10, endLine: 250, quote: makeQuote(lines, 10, 250) });
  assert.equal(placeDraft(cut, ctx, lines).status, 'outdated');
});

test('placeDraft: old side and whole-file drafts', () => {
  const old = draft({ side: 'old', commit: 'p1', line: 2, endLine: 2, quote: ['gone'] });
  assert.deepEqual(placeDraft(old, ctx, null), { status: 'exact', path: 'a.go', side: 'old', line: 2, endLine: 2 });
  // The deletions belong to the selection's oldest change: with another
  // start they are another change's, same parent or not.
  assert.equal(placeDraft(old, { ...ctx, from: 'aa' }, ['gone']).status, 'elsewhere');
  assert.equal(placeDraft(old, { ...ctx, from: 'aa', oldCommit: 'p0' }, ['gone']).status, 'elsewhere');
  // A longer range from the same start still has them.
  assert.equal(placeDraft(old, { ...ctx, to: 'zz', newCommit: 'c8' }, null).status, 'exact');
  // The parent was rewritten.
  assert.equal(placeDraft(old, { ...ctx, oldCommit: 'p1b' }, ['x', 'y', 'gone']).line, 3);
  const file = draft({ kind: 'file', line: 0, endLine: 0, quote: [] });
  assert.equal(placeDraft(file, ctx, null).status, 'exact');
  assert.equal(placeDraft({ ...file, commit: 'c1' }, ctx, null).status, 'exact');
  assert.equal(placeDraft({ ...file, to: 'zz', commit: 'c7' }, ctx, null).status, 'elsewhere');
});

test('lineLabel and excerpt', () => {
  assert.equal(lineLabel(comment()), '3');
  assert.equal(lineLabel(comment({ line: 3, endLine: 9 })), '3–9');
  assert.equal(lineLabel(comment({ side: 'old' })), 'old 3');
  assert.equal(lineLabel(comment(), { status: 'moved', line: 12, endLine: 12 }), '12');
  // An outdated placement has no line: the comment's own is shown.
  assert.equal(lineLabel(comment(), { status: 'outdated', line: 0, endLine: 0 }), '3');
  assert.equal(lineLabel(comment({ kind: 'file' })), 'file');
  assert.equal(excerpt(comment({ quote: ['', '   ', '\treturn x', 'y'] })), 'return x');
  assert.equal(excerpt(comment({ quote: ['', ''] })), '');
  assert.equal(excerpt(comment({ quote: [] })), '');
});

test('groupComments: files in diff order, lines in order, the rest apart', () => {
  let n = 0;
  const entry = (path, line, status = 'exact', over = {}) => ({
    comment: comment({ id: `c${++n}`, path, line, endLine: line, created: `2026-01-01T00:00:${String(n).padStart(2, '0')}Z`, ...over }),
    placement: { status, line: status === 'exact' || status === 'moved' || status === 'pending' ? (over.shown ?? line) : 0, endLine: line },
  });
  const entries = [
    entry('src/b.go', 30),
    entry('src/a.go', 9),
    entry('zzz/not-in-diff.go', 1),
    entry('src/b.go', 4),
    entry('src/b.go', 0, 'exact', { kind: 'file' }),
    entry('aaa/not-in-diff.go', 1),
    entry('src/a.go', 50, 'outdated'),
    entry('other.go', 2, 'elsewhere'),
    entry('src/b.go', 4, 'exact', { side: 'old' }),
    entry('src/b.go', 99, 'moved', { shown: 2 }), // found again at line 2
    entry('src/b.go', 4),
    entry('src/a.go', 7, 'pending'),
    entry('another.go', 1, 'outdated'),
  ];
  const got = groupComments(entries, ['src/b.go', 'src/a.go']);
  assert.deepEqual(got.files.map((f) => f.path), ['src/b.go', 'src/a.go', 'aaa/not-in-diff.go', 'zzz/not-in-diff.go']);
  // File comment first, then by the line shown; old before new on one
  // line, then by age.
  assert.deepEqual(got.files[0].entries.map((e) => e.comment.id), ['c5', 'c10', 'c9', 'c4', 'c11', 'c1']);
  assert.deepEqual(got.files[1].entries.map((e) => e.comment.id), ['c12', 'c2']);
  assert.deepEqual(got.outdated.map((e) => e.comment.path), ['src/a.go', 'another.go']);
  assert.deepEqual(got.elsewhere.map((e) => e.comment.path), ['other.go']);
  assert.deepEqual(groupComments([], ['a']), { files: [], outdated: [], elsewhere: [] });
  // A comment shows under the path its placement names (a renamed file).
  const renamed = { comment: comment({ id: 'r', path: 'old/name.go' }), placement: { status: 'moved', path: 'new/name.go', line: 3, endLine: 3 } };
  assert.deepEqual(groupComments([renamed], ['new/name.go']).files.map((f) => f.path), ['new/name.go']);
  // The input is not reordered.
  assert.equal(entries[0].comment.id, 'c1');
});

test('uncover opens collapsed runs around commented rows', () => {
  const gaps = [{ start: 0, end: 40 }, { start: 60, end: 100 }];
  // Nothing hidden there: the very same array comes back.
  assert.equal(uncover(gaps, 45, 50), gaps);
  assert.equal(uncover(gaps, 43, 57), gaps);
  // Three lines of context either side of the row.
  assert.deepEqual(uncover(gaps, 20, 21), [{ start: 0, end: 17 }, { start: 24, end: 40 }, { start: 60, end: 100 }]);
  // Near the edge of a run the small leftover is shown too.
  assert.deepEqual(uncover(gaps, 2, 3), [{ start: 6, end: 40 }, { start: 60, end: 100 }]);
  assert.deepEqual(uncover(gaps, 97, 100), [{ start: 0, end: 40 }, { start: 60, end: 94 }]);
  // Context alone reaching into a run opens that much of it.
  assert.deepEqual(uncover(gaps, 41, 42), [{ start: 0, end: 38 }, { start: 60, end: 100 }]);
  // A range across both runs.
  assert.deepEqual(uncover(gaps, 30, 70), [{ start: 0, end: 27 }, { start: 73, end: 100 }]);
  // A whole run.
  assert.deepEqual(uncover([{ start: 10, end: 16 }], 12, 13), []);
  assert.deepEqual(uncover([], 1, 2), []);
  assert.deepEqual(gaps, [{ start: 0, end: 40 }, { start: 60, end: 100 }]); // not mutated
});
