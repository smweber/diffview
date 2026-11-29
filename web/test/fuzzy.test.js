import test from 'node:test';
import assert from 'node:assert/strict';
import { fuzzyMatch, fuzzyScore, createSearch, rank } from '../js/fuzzy.js';

const score = (q, t) => fuzzyMatch(q, t)?.score ?? null;

test('query characters must appear in order', () => {
  assert.notEqual(fuzzyMatch('mgo', 'cmd/server/main.go'), null);
  assert.equal(fuzzyMatch('ogm', 'main.go'), null);
  assert.equal(fuzzyMatch('mainn', 'main.go'), null);
  assert.equal(fuzzyMatch('longer than text', 'a'), null);
});

test('matching ignores case', () => {
  assert.notEqual(fuzzyMatch('README', 'docs/readme.md'), null);
  assert.notEqual(fuzzyMatch('readme', 'README.md'), null);
});

test('an empty query matches everything with no positions', () => {
  assert.deepEqual(fuzzyMatch('', 'a/b.txt'), { score: 0, positions: [] });
});

test('positions point at the matched characters', () => {
  const hit = fuzzyMatch('main', 'cmd/server/main.go');
  assert.deepEqual(hit.positions, [11, 12, 13, 14]);
  const text = 'web/js/fileview.js';
  const fv = fuzzyMatch('fv', text);
  assert.deepEqual(fv.positions.map((p) => text[p]), ['f', 'v']);
  assert.equal(fv.positions[0], 7); // the f starting the file name
});

test('positions are strictly increasing for repeated letters', () => {
  const hit = fuzzyMatch('aaa', 'a/ba/aa.txt');
  assert.equal(hit.positions.length, 3);
  assert.ok(hit.positions[0] < hit.positions[1] && hit.positions[1] < hit.positions[2]);
});

test('adjacent runs beat scattered letters', () => {
  assert.ok(score('tree', 'web/js/tree.js') > score('tree', 'tools/report/extra_helpers.js'));
});

test('file name matches beat directory matches', () => {
  assert.ok(score('server', 'cmd/main/server.go') > score('server', 'cmd/server/main.go'));
});

test('segment and word starts beat mid-word matches', () => {
  assert.ok(score('fv', 'web/js/file_view.js') > score('fv', 'web/js/offvalue.js'));
  assert.ok(score('fv', 'web/js/fileView.js') > score('fv', 'web/js/safevalue.js'));
});

test('shorter paths win ties', () => {
  assert.ok(score('a.go', 'a.go') > score('a.go', 'a.go.bak'));
});

test('rank puts changed files first, then better matches', () => {
  const items = [
    { path: 'src/main.go', changed: null },
    { path: 'docs/domain.md', changed: { status: 'M' } },
    { path: 'cmd/main/main.go', changed: null },
    { path: 'unrelated.txt', changed: { status: 'A' } },
  ];
  assert.deepEqual(rank('main', items).map((r) => r.item.path), ['docs/domain.md', 'src/main.go', 'cmd/main/main.go']);
  assert.deepEqual(rank('', items).map((r) => r.item.path), ['docs/domain.md', 'unrelated.txt', 'cmd/main/main.go', 'src/main.go']);
  assert.equal(rank('', items, 2).length, 2);
  assert.deepEqual(rank('zzz', items), []);
});

// A repo-like list: n paths across nested directories with varied names.
function bigList(n) {
  const dirs = ['src', 'pkg', 'internal', 'cmd', 'web', 'lib', 'tools', 'docs', 'testdata', 'vendor'];
  const names = ['handler', 'request', 'server', 'client', 'parser', 'render', 'config', 'loader', 'worker', 'schema'];
  const exts = ['go', 'ts', 'js', 'py', 'ex', 'sql', 'md', 'toml'];
  const items = [];
  for (let i = 0; i < n; i++) {
    const a = dirs[i % 10];
    const b = names[(i >> 3) % 10];
    const c = names[(i >> 7) % 10];
    items.push({ path: `${a}/${b}${i % 97}/${c}/module_${i}/${names[i % 10]}_${names[(i >> 2) % 10]}.${exts[i % 8]}`, changed: i % 5003 === 0 ? { status: 'M' } : null });
  }
  return items;
}

test('the fast scorer and the position-reporting one agree', () => {
  const texts = ['cmd/server/main.go', 'web/js/fileView.js', 'a/ba/aa.txt', 'README.md', 'x', 'docs/a b/c_d-e.F', ...bigList(300).map((i) => i.path)];
  const queries = ['', 'a', 'm', 'mg', 'main', 'fv', 'aaa', 'readme', 'cdef', 'hndlr', 'srvgo', 'module_42', 'zzz', 'pkgreqcfg'];
  for (const text of texts) {
    for (const q of queries) {
      const slow = fuzzyMatch(q, text);
      const fast = fuzzyScore(q, text);
      if (slow === null) assert.equal(fast, -Infinity, `${q} / ${text}`);
      else assert.ok(Math.abs(slow.score - fast) < 1e-9, `${q} / ${text}: ${slow.score} vs ${fast}`);
    }
  }
  // The scratch rows are reused: a long text then a short one, and back.
  const long = 'd/'.repeat(400) + 'needle.txt';
  assert.equal(fuzzyScore('needle', long), fuzzyMatch('needle', long).score);
  assert.equal(fuzzyScore('ab', 'a/b'), fuzzyMatch('ab', 'a/b').score);
  assert.equal(fuzzyScore('needle', long), fuzzyMatch('needle', long).score);
});

test('a search narrows from the previous query and gives the same answer as a fresh one', () => {
  const items = bigList(4000);
  const search = createSearch(items);
  const paths = (results) => results.map((r) => r.item.path);
  for (const q of ['', 'h', 'hn', 'hnd', 'hndl', 'hndlr', 'hndlr4', 'hnd', 's', 'srv', 'x', '']) {
    assert.deepEqual(paths(search(q, 20)), paths(rank(q, items, 20)), `query ${JSON.stringify(q)}`);
  }
});

test('100,000 paths stay interactive, a keystroke at a time', () => {
  const items = bigList(100000);
  const search = createSearch(items);
  const time = (q) => {
    const start = performance.now();
    const hits = search(q, 50);
    return [performance.now() - start, hits.length];
  };
  time('zz'); // warm up
  const report = [];
  let worst = 0;
  // Typed one character at a time, as the finder sees it; then cold
  // queries (nothing to narrow from), including a long one.
  for (const q of ['', 'r', 're', 'req', 'reqh', 'reqha', 'reqhan', 'reqhand', 'reqhandl', 'reqhandle', 'reqhandler', 'm', 'srvcfggo', 'module_99999', 'loaderschematoml']) {
    const [ms, n] = time(q);
    worst = Math.max(worst, ms);
    report.push(`${JSON.stringify(q)} ${ms.toFixed(0)}ms/${n}`);
  }
  console.log('finder over 100k paths: ' + report.join('  '));
  // Budget: generous for a loaded CI machine; typical is well under 100 ms.
  assert.ok(worst < 400, `slowest query took ${worst.toFixed(0)} ms`);
});
