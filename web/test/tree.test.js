import test from 'node:test';
import assert from 'node:assert/strict';
import { buildTree, flatten, parentDirs } from '../js/tree.js';

const info = (status, added = 0, removed = 0) => ({ status, added, removed });

// shape renders a tree as indented names, for compact assertions.
function shape(root, isExpanded = () => true) {
  return flatten(root, isExpanded).map(({ node, depth }) => '  '.repeat(depth) + node.name + (node.dir ? '/' : ''));
}

test('buildTree nests files and sorts directories first', () => {
  const root = buildTree(['b.txt', 'src/z.go', 'src/a.go', 'a.txt', 'lib/x.ex', 'lib/y.ex']);
  assert.deepEqual(shape(root), ['lib/', '  x.ex', '  y.ex', 'src/', '  a.go', '  z.go', 'a.txt', 'b.txt']);
  assert.equal(root.files, 6);
  assert.equal(root.changed, 0);
});

test('single-child directory chains are folded into one row', () => {
  const root = buildTree([
    'pkg/config/internal/loader/loader.go',
    'pkg/config/internal/loader/testdata/sample.toml',
    'pkg/config/schema/v1/settings.sql',
    'top.txt',
  ]);
  assert.deepEqual(shape(root), [
    'pkg/config/',
    '  internal/loader/',
    '    testdata/',
    '      sample.toml',
    '    loader.go',
    '  schema/v1/',
    '    settings.sql',
    'top.txt',
  ]);
  const pkg = root.children[0];
  assert.equal(pkg.path, 'pkg/config');
  assert.equal(pkg.children[0].path, 'pkg/config/internal/loader');
  assert.equal(pkg.children[1].path, 'pkg/config/schema/v1');
});

test('a chain stops at a directory that holds a file', () => {
  const root = buildTree(['a/b/c/d.txt', 'a/b/e.txt']);
  assert.deepEqual(shape(root), ['a/b/', '  c/', '    d.txt', '  e.txt']);
  // A single file never folds into its directory.
  assert.deepEqual(shape(buildTree(['x/y/z.txt'])), ['x/y/', '  z.txt']);
});

test('counts roll up through folded and unfolded directories', () => {
  const changed = new Map([
    ['src/a.go', info('M', 3, 1)],
    ['src/deep/down/b.go', info('A', 10, 0)],
    ['docs/gone.md', info('D', 0, 7)],
  ]);
  const root = buildTree(['src/a.go', 'src/deep/down/b.go', 'src/c.go', 'docs/gone.md', 'README.md'], changed);
  assert.deepEqual([root.files, root.changed, root.added, root.removed], [5, 3, 13, 8]);
  const [docs, src] = root.children;
  assert.deepEqual([docs.name, docs.changed, docs.removed], ['docs', 1, 7]);
  assert.deepEqual([src.files, src.changed, src.added, src.removed], [3, 2, 13, 1]);
  const down = src.children[0];
  assert.deepEqual([down.name, down.path, down.added, down.changed], ['deep/down', 'src/deep/down', 10, 1]);
  assert.equal(down.children[0].info.status, 'A');
  assert.equal(src.children[2].info, null); // c.go is unchanged
});

test('duplicate paths are listed once', () => {
  const root = buildTree(['a.txt', 'a.txt', 'd/b.txt', 'd/b.txt']);
  assert.equal(root.files, 2);
});

test('a file and a directory may share a name', () => {
  // "a" deleted as a file and re-created as a directory in one diff.
  const root = buildTree(['a', 'a/b.txt'], new Map([['a', info('D', 0, 1)]]));
  assert.deepEqual(shape(root), ['a/', '  b.txt', 'a']);
});

test('flatten skips the children of collapsed directories', () => {
  const root = buildTree(['a/b/x.txt', 'a/c/y.txt', 'z.txt']);
  assert.deepEqual(shape(root, (d) => d.path !== 'a/b'), ['a/', '  b/', '  c/', '    y.txt', 'z.txt']);
  assert.deepEqual(shape(root, () => false), ['a/', 'z.txt']);
});

test('an empty list gives an empty root', () => {
  const root = buildTree([]);
  assert.deepEqual(root.children, []);
  assert.deepEqual(flatten(root, () => true), []);
});

test('parentDirs lists containing directories, deepest first', () => {
  assert.deepEqual(parentDirs('a/b/c.txt'), ['a/b', 'a']);
  assert.deepEqual(parentDirs('c.txt'), []);
});
