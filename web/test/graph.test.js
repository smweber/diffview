import test from 'node:test';
import assert from 'node:assert/strict';
import { layoutGraph, railPath } from '../js/graph.js';

// What /api/log returns for testdata/mkrepo.sh's repo (jj 0.47, curved style).
const FIXTURE = [
  ['@  ', '│'], // working copy
  ['│ ○  ', '╭─┤'], // merge of the two branches
  ['│ ○  ', '│ │'], // empty WIP change
  ['│ ○  ', '│ │'], // side branch
  ['○ │  ', '├─╯'], // main line; the side branch forks off below it
  ['○  ', '│'],
  ['○  ', '│'],
  ['○  ', '│'],
  ['◆  '], // root
];

// draw renders a layout back to characters, one string per line, so the
// expectations read like the graph: | - for rails, + where they meet,
// and the node kind's initial.
function draw(layout) {
  const out = [];
  for (let line = 0; line < layout.lines; line++) {
    let s = '';
    for (let col = 0; col < layout.cols; col++) {
      const c = layout.cells.find((x) => x.line === line && x.col === col);
      if (!c) s += ' ';
      else if (c.node) s += { wc: '@', normal: 'o', immutable: '#', conflict: 'x', elided: '~' }[c.node];
      else s += (c.up || c.down) && (c.left || c.right) ? '+' : c.up || c.down ? '|' : '-';
    }
    out.push(s.trimEnd());
  }
  return out;
}
const cell = (layout, line, col) => layout.cells.find((x) => x.line === line && x.col === col);
const edges = (c) => ['up', 'down', 'left', 'right'].filter((e) => c[e]).join(' ');

test('a linear run: nodes joined by rails through both lines of each row', () => {
  const g = layoutGraph(FIXTURE);
  assert.equal(g.length, FIXTURE.length);
  for (const i of [5, 6, 7]) {
    assert.deepEqual(draw(g[i]), ['o', '|']);
    assert.equal(edges(cell(g[i], 0, 0)), 'up down');
    assert.equal(edges(cell(g[i], 1, 0)), 'up down');
  }
  assert.ok(g.every((x) => x.cols === 3), 'every row is as wide as the widest');
});

test('the working copy starts its rail; the root ends it', () => {
  const g = layoutGraph(FIXTURE);
  assert.deepEqual(draw(g[0]), ['@', '|']);
  assert.equal(cell(g[0], 0, 0).node, 'wc');
  assert.equal(edges(cell(g[0], 0, 0)), 'down', 'nothing above the first row');
  const root = g[g.length - 1];
  assert.equal(root.lines, 2, 'a one-line graph still fills a two-line row');
  assert.deepEqual(draw(root), ['#', '']);
  assert.equal(cell(root, 0, 0).node, 'immutable');
  assert.equal(edges(cell(root, 0, 0)), 'up');
});

test('a side branch runs beside the main rail', () => {
  const g = layoutGraph(FIXTURE);
  assert.deepEqual(draw(g[2]), ['| o', '| |']);
  assert.equal(edges(cell(g[2], 0, 0)), 'up down');
  assert.equal(edges(cell(g[2], 0, 2)), 'up down');
  assert.equal(cell(g[2], 0, 2).node, 'normal');
});

test('a merge and a fork connect the two rails', () => {
  const g = layoutGraph(FIXTURE);
  // ╭─┤ under the merge: the main rail turns in from the left column.
  assert.deepEqual(draw(g[1]), ['| o', '+-+']);
  assert.equal(edges(cell(g[1], 0, 2)), 'down', 'the merge is a head: nothing above it');
  assert.equal(edges(cell(g[1], 0, 0)), 'up down');
  // jj prints ╭ there although the rail from @ carries on through it; the
  // layout joins it up rather than leave a break.
  assert.equal(edges(cell(g[1], 1, 0)), 'up down right');
  assert.equal(edges(cell(g[1], 1, 1)), 'left right');
  assert.equal(edges(cell(g[1], 1, 2)), 'up down left');
  // ├─╯ under "Tune schema": the side branch joins the main rail.
  assert.deepEqual(draw(g[4]), ['o |', '+-+']);
  assert.equal(edges(cell(g[4], 1, 0)), 'up down right');
  assert.equal(edges(cell(g[4], 1, 2)), 'up left');
  assert.equal(edges(cell(g[4], 0, 0)), 'up down');
});

test('elided revisions: a cut in the rail, with jj\'s label kept', () => {
  // `jj log -r 'root() | @ | <merge>'` on the fixture.
  const g = layoutGraph([
    ['@  ', '│', '~  (elided revisions)'],
    ['│ ○  ', '│ │', '│ ~  (elided revisions)', '├─╯'],
    ['◆  '],
  ]);
  assert.deepEqual(draw(g[0]), ['@', '|', '~']);
  assert.deepEqual(g[0].labels, ['', '', '(elided revisions)']);
  assert.equal(cell(g[0], 2, 0).node, 'elided');
  assert.equal(edges(cell(g[0], 2, 0)), 'up down', 'the rail continues past the cut');
  assert.equal(g[1].lines, 4);
  assert.deepEqual(draw(g[1]), ['| o', '| |', '| ~', '+-+']);
  assert.deepEqual(g[1].labels, ['', '', '(elided revisions)', '']);
  assert.equal(edges(cell(g[1], 2, 2)), 'up down');
  assert.deepEqual(draw(g[2]), ['#', '']);
});

test('conflicts, and jj\'s square style', () => {
  const g = layoutGraph([['×  ', '│'], ['│ ○  ', '┌─┤'], ['○ │  ', '├─┘'], ['◆  ']]);
  assert.equal(cell(g[0], 0, 0).node, 'conflict');
  assert.equal(edges(cell(g[1], 1, 0)), 'up down right');
  assert.equal(edges(cell(g[2], 1, 2)), 'up left');
});

test('a node with its merge edge on the same line', () => {
  // What jj prints for a merge when the template has a single line.
  const g = layoutGraph([['○─╮  ', '│ │'], ['│ ○  ', '├─╯'], ['○  ']]);
  assert.equal(edges(cell(g[0], 0, 0)), 'down right');
  assert.equal(edges(cell(g[0], 0, 2)), 'down left');
  assert.equal(g[2].lines, 2);
});

test('padding carries rails through a one-line row in the middle', () => {
  const g = layoutGraph([['○  ', '│'], ['│ ○  '], ['○ │  ', '├─╯'], ['◆  ']]);
  assert.deepEqual(draw(g[1]), ['| o', '| |']);
});

test('text that is not a graph is refused, not guessed at', () => {
  assert.equal(layoutGraph([]), null);
  assert.equal(layoutGraph([['@  ', '│'], undefined]), null, 'a change without a graph');
  assert.equal(layoutGraph([['@  ', '|'], ['o  ', '|'], ['+  ']]), null, 'ascii style');
  assert.equal(layoutGraph([['│  '], ['○  ']]), null, 'a first line without a node');
});

test('railPath draws edge-to-centre lines, rounded corners, and gaps around nodes', () => {
  // │ in cell (line 0, col 0) of an 8×16 grid: one vertical line.
  assert.equal(railPath([{ line: 0, col: 0, node: null, up: true, down: true }], 8, 16), 'M4 0L4 8M4 16L4 8');
  // ╯ at (1, 2): a curve from the top edge to the left edge.
  assert.equal(railPath([{ line: 1, col: 2, node: null, up: true, left: true }], 8, 16), 'M20 16Q20 24 16 24');
  // ├ is not a plain corner: three straight strokes.
  assert.equal(railPath([{ line: 0, col: 0, node: null, up: true, down: true, right: true }], 8, 16).split('M').length - 1, 3);
  // A node's lines stop short of the centre.
  assert.equal(railPath([{ line: 0, col: 0, node: 'normal', up: true, down: true }], 8, 16, 3), 'M4 0L4 5M4 16L4 11');
  assert.equal(railPath([{ line: 0, col: 0, node: 'wc', down: true }], 8, 16, 3), 'M4 16L4 11');
  assert.equal(railPath([], 8, 16), '');
});

test('rails are continuous from row to row', () => {
  // Wherever a cell reaches down, the cell below (in this row or the next
  // change's) reaches up, and the other way round.
  const g = layoutGraph(FIXTURE);
  const rows = [];
  for (const layout of g) {
    for (let line = 0; line < layout.lines; line++) rows.push(layout.cells.filter((c) => c.line === line));
  }
  for (let r = 0; r + 1 < rows.length; r++) {
    for (const c of rows[r]) {
      const below = rows[r + 1].find((x) => x.col === c.col);
      assert.equal(Boolean(c.down), Boolean(below && below.up), `row ${r} col ${c.col}`);
    }
    for (const c of rows[r + 1]) {
      const above = rows[r].find((x) => x.col === c.col);
      assert.equal(Boolean(c.up), Boolean(above && above.down), `row ${r + 1} col ${c.col} upward`);
    }
  }
});
