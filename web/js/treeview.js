// The Files panel: a directory tree of the selection's changed files, or of
// every file at the selection's newest change. Tree building is in tree.js.
import { h } from './dom.js';
import { prefs } from './prefs.js';
import { buildTree, flatten, parentDirs } from './tree.js';

const INDENT = 14; // px per level

// createTreePanel wires up the panel in the page.
//   onOpen(path, info)   a file row was clicked; info is null if unchanged
//   loadAllFiles()       resolves to every path at the selection's newest change
//   isViewed(path)       whether a changed file is marked viewed
//   commentCount(path)   comments showing on the file in this selection
export function createTreePanel({ onOpen, loadAllFiles, isViewed, commentCount = () => 0 }) {
  const treeEl = document.getElementById('tree');
  const modeButtons = [...document.querySelectorAll('button[data-tree-mode]')];

  let mode = prefs.get('tree.mode', 'changed') === 'all' ? 'all' : 'changed';
  let changed = new Map(); // path -> FileInfo of the current diff
  let allFiles = null; // paths, once loaded for the current selection
  let root = buildTree([]);
  let current = null; // path highlighted as "in view"
  // An unchanged file opened by name (link, finder): it gets a row even in
  // Changed mode, or there would be nothing to highlight.
  let extra = null;
  // The current row still has to be scrolled into view; the list it is in
  // may load, and so render, later.
  let pendingReveal = false;
  let seq = 0;
  // What the user explicitly opened or closed, by directory path. It is not
  // tied to a selection, so the state carries over wherever the path exists.
  const toggled = new Map();
  const rowsByPath = new Map(); // path -> the row element drawn for it

  // Changed mode shows everything; All mode opens only what leads to a
  // change, or a whole repo would unfold.
  const expanded = (dir) => toggled.get(dir.path) ?? (mode === 'changed' || dir.changed > 0);

  for (const b of modeButtons) {
    b.addEventListener('click', () => setMode(b.dataset.treeMode));
  }

  treeEl.addEventListener('click', (ev) => {
    const row = ev.target.closest('.tree-row');
    if (!row) return;
    const path = row.dataset.path;
    if (row.dataset.dir !== undefined) {
      toggled.set(path, row.getAttribute('aria-expanded') !== 'true');
      render();
    } else {
      onOpen(path, changed.get(path) || null);
    }
  });
  treeEl.addEventListener('keydown', (ev) => {
    if (ev.key !== 'Enter' && ev.key !== ' ') return;
    const row = ev.target.closest('.tree-row');
    if (!row) return;
    ev.preventDefault();
    row.click();
  });

  function setMode(next) {
    mode = next === 'all' ? 'all' : 'changed';
    prefs.set('tree.mode', mode);
    rebuild();
  }

  async function rebuild() {
    for (const b of modeButtons) b.setAttribute('aria-pressed', String(b.dataset.treeMode === mode));
    const mine = ++seq;
    if (mode === 'all' && !allFiles) {
      treeEl.replaceChildren(h('div', { class: 'empty-note' }, 'Loading…'));
      try {
        const files = await loadAllFiles();
        if (mine !== seq) return;
        allFiles = files;
      } catch (err) {
        if (mine !== seq) return;
        treeEl.replaceChildren(h('div', { class: 'inline-error' }, err.message));
        return;
      }
    }
    // Deleted files are not in the newest change's tree but belong to the diff.
    const paths = mode === 'all' ? [...allFiles, ...changed.keys()] : [...changed.keys()];
    if (extra) paths.push(extra);
    root = buildTree(paths, changed);
    render();
  }

  function render() {
    const rows = flatten(root, expanded);
    if (rows.length === 0) {
      rowsByPath.clear();
      treeEl.replaceChildren(h('div', { class: 'empty-note' }, mode === 'all' ? 'No files.' : 'No changed files.'));
      return;
    }
    rowsByPath.clear();
    const els = rows.map(({ node, depth }) => {
      const el = node.dir ? dirRow(node, depth) : fileRow(node, depth);
      // A deleted file and a new directory can share a path; the file wins.
      if (!node.dir || !rowsByPath.has(node.path)) rowsByPath.set(node.path, el);
      return el;
    });
    treeEl.replaceChildren(...els);
    markCurrent(pendingReveal);
  }

  function counts(added, removed) {
    return h('span', { class: 'counts' },
      added ? h('span', { class: 'added' }, `+${added}`) : null,
      removed ? h('span', { class: 'removed' }, `−${removed}`) : null);
  }

  function commentBadge(path) {
    const n = commentCount(path);
    const label = `${n} comment${n === 1 ? '' : 's'}`;
    return n ? h('span', { class: 'cmt-count', title: label, role: 'img', 'aria-label': label }, String(n)) : null;
  }

  function dirRow(node, depth) {
    return h('div',
      {
        class: 'tree-row tree-dir',
        role: 'treeitem',
        tabindex: '0',
        'aria-expanded': String(expanded(node)),
        style: `padding-left:${depth * INDENT + 4}px`,
        title: node.path,
        dataset: { path: node.path, dir: '' },
      },
      h('span', { class: 'twisty' }),
      h('span', { class: 'name' }, node.name),
      node.changed ? counts(node.added, node.removed) : null);
  }

  function fileRow(node, depth) {
    const info = node.info;
    let cls = 'tree-row tree-file';
    if (!info) cls += ' unchanged';
    else if (isViewed(node.path)) cls += ' viewed';
    return h('div',
      {
        class: cls,
        role: 'treeitem',
        tabindex: '0',
        style: `padding-left:${depth * INDENT + 4}px`,
        title: info && info.oldPath ? `${info.oldPath} → ${node.path}` : node.path,
        dataset: { path: node.path },
      },
      h('span', { class: 'twisty none' }),
      h('span', { class: 'name' }, node.name),
      commentBadge(node.path),
      info ? counts(info.added, info.removed) : null,
      info ? h('span', { class: 'badge ' + info.status }, info.status) : null);
  }

  // rowFor finds the row showing `path`: its own, or — when it sits inside a
  // collapsed directory — the nearest visible directory above it. (A folded
  // row "a/b/c" is keyed by its deepest path, which is always among the
  // parents of anything inside it.)
  function rowFor(path) {
    for (const candidate of [path, ...parentDirs(path)]) {
      const row = rowsByPath.get(candidate);
      if (row) return row;
    }
    return null;
  }

  function markCurrent(scroll) {
    treeEl.querySelector('.tree-row.current')?.classList.remove('current');
    if (!current) return;
    const row = rowFor(current);
    if (!row) return;
    row.classList.add('current');
    if (!scroll) return;
    row.scrollIntoView({ block: 'nearest' });
    if (row.dataset.path === current) pendingReveal = false; // its own row, not an ancestor's
  }

  return {
    // setDiff shows a new selection's files. `sameTree` says the file list
    // at the newest change cannot have changed (same commit).
    setDiff(diff, sameTree) {
      changed = new Map(diff.files.map((f) => [f.path, f]));
      if (!sameTree) allFiles = null;
      return rebuild();
    },
    // setCurrent highlights the file in view (null: none). With `reveal`
    // the file was asked for by name: the directories above it are opened,
    // it gets a row even if the tree would not list it (an unchanged file in
    // Changed mode), and the row is scrolled into view — now, or as soon as
    // the list it belongs to has loaded and rendered.
    setCurrent(path, { reveal = false } = {}) {
      // The extra row stays while its file stays current, however the
      // later calls are made.
      const wanted = path && (reveal || path === extra) && !changed.has(path) ? path : null;
      const relist = wanted !== extra;
      extra = wanted;
      if (reveal && path) {
        for (const dir of parentDirs(path)) toggled.set(dir, true);
        current = path;
        pendingReveal = true;
        if (relist) rebuild();
        else render();
        return;
      }
      if (path !== current) pendingReveal = false;
      if (relist) {
        current = path;
        rebuild();
        return;
      }
      if (path === current) return;
      current = path;
      markCurrent(true);
    },
    // refresh redraws rows after viewed marks changed.
    refresh: render,
    get mode() {
      return mode;
    },
  };
}
