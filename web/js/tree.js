// Pure helpers for the Files panel: a directory tree built from a flat list
// of paths, with change counts rolled up and single-child directory chains
// folded into one row. No DOM in here.

// buildTree returns the root directory node for `paths`. `changed` maps a
// path to its /api/diff FileInfo. Nodes:
//
//   directory {dir: true, name, path, children, files, changed, added, removed}
//   file      {dir: false, name, path, info}          info is null if unchanged
//
// A directory's `path` is its full path; its `name` may span several levels
// ("a/b/c") when each of them has nothing but the next. The tallies count
// every file below it. Children are sorted directories first, then by name.
export function buildTree(paths, changed = new Map()) {
  const root = newDir('', '');
  for (const path of new Set(paths)) {
    const parts = path.split('/');
    let node = root;
    let prefix = '';
    for (let i = 0; i < parts.length - 1; i++) {
      prefix = prefix ? prefix + '/' + parts[i] : parts[i];
      let child = node.dirs.get(parts[i]);
      if (!child) {
        child = newDir(parts[i], prefix);
        node.dirs.set(parts[i], child);
      }
      node = child;
    }
    node.children.push({ dir: false, name: parts[parts.length - 1], path, info: changed.get(path) || null });
  }
  return finish(root);
}

function newDir(name, path) {
  return { dir: true, name, path, dirs: new Map(), children: [], files: 0, changed: 0, added: 0, removed: 0 };
}

const byName = (a, b) => (a.name < b.name ? -1 : a.name > b.name ? 1 : 0);

function finish(node) {
  const dirs = [...node.dirs.values()].map(finish).map(compact).sort(byName);
  const files = node.children.sort(byName);
  delete node.dirs;
  node.children = [...dirs, ...files];
  for (const d of dirs) {
    node.files += d.files;
    node.changed += d.changed;
    node.added += d.added;
    node.removed += d.removed;
  }
  for (const f of files) {
    node.files++;
    if (!f.info) continue;
    node.changed++;
    node.added += f.info.added || 0;
    node.removed += f.info.removed || 0;
  }
  return node;
}

// compact folds a directory whose only child is a directory into that child.
// The child is already compacted, so one step folds a whole chain.
function compact(dir) {
  const only = dir.children.length === 1 ? dir.children[0] : null;
  if (!only || !only.dir) return dir;
  only.name = dir.name + '/' + only.name;
  return only;
}

// flatten lists the rows to draw, top to bottom: every node whose ancestors
// are all expanded, with its depth. isExpanded(dirNode) decides.
export function flatten(root, isExpanded) {
  const rows = [];
  const walk = (node, depth) => {
    for (const child of node.children) {
      rows.push({ node: child, depth });
      if (child.dir && isExpanded(child)) walk(child, depth + 1);
    }
  };
  walk(root, 0);
  return rows;
}

// parentDirs returns the directories containing path, deepest first:
// "a/b/c.txt" -> ["a/b", "a"].
export function parentDirs(path) {
  const out = [];
  for (let at = path.lastIndexOf('/'); at > 0; at = path.lastIndexOf('/', at - 1)) {
    out.push(path.slice(0, at));
  }
  return out;
}
