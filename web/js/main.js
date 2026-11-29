// Wires the page together: which selection is shown, the URL, reloading,
// and the shortcuts. The parts live in their own modules.
import { api } from './api.js';
import { changeIdEl, createChangesPanel } from './changes.js';
import { createCodeView } from './codeview.js';
import { createDiffPane } from './diffpane.js';
import { h } from './dom.js';
import { watchRepo } from './events.js';
import { createFinder } from './finder.js';
import { changeRef, firstLine } from './format.js';
import { sameSelection } from './hash.js';
import { initKeys, withKey } from './help.js';
import { prefs } from './prefs.js';
import { rangeBetween, selectionOf, step } from './range.js';
import { createRouter } from './router.js';
import { initSidebar } from './sidebar.js';
import { createTreePanel } from './treeview.js';
import { setViewed, viewedState } from './viewed.js';

const mainEl = document.getElementById('main');
const filesEl = document.getElementById('files');
const selectionEl = document.getElementById('selection');
const totalsEl = document.getElementById('totals');
const noticeEl = document.getElementById('notice');
const pillEl = document.getElementById('pill');
const wrapBox = document.getElementById('wrap');
const viewButtons = [...document.querySelectorAll('button[data-view]')];

const state = {
  sel: null, // {from, to}: change ids of the selection shown
  diff: null, // its /api/diff response
  open: null, // path of the unchanged file shown instead of the diff
  anchorId: null, // where a shift-click range starts
  tree: null, // {commit, promise}: all files at the newest change
  loaded: null, // {opId, wc}: repo state the page's data was loaded at
  latest: null, // {opId, wc}: repo state the server last reported
  stale: false, // a file's rows did not match the list (see fileview onStale)
};
// Operation ids already superseded by a snapshot of ours; the event stream
// may still deliver one late, and that must not look like news.
let staleOps = new Set();
const seenOps = new Set();
// The revset the change list was asked for ('' = default). The URL's
// `log=` is written from this, not from what the list currently shows: the
// list may still be loading when the URL is rewritten.
let logRevset = '';
let view = prefs.get('view', 'unified') === 'split' ? 'split' : 'unified';
let diffScroll = 0; // the diff's scroll position while a file is open
let settling = 0; // > 0 while a load is rearranging the page
let routeTimer = null;
let selectSeq = 0;
let reloading = false;

// ---- parts ----

const sidebar = initSidebar();
const router = createRouter(onNavigate);
const changes = createChangesPanel({
  onPick: pick,
  onRevset: (revset) => {
    logRevset = revset;
    writeRoute(false);
  },
});
const pane = createDiffPane({
  getView: () => view,
  // By commit id, not change id: the rows must be those of the commits the
  // file list was made from, even if the change was rewritten since.
  fetchRows: (info) => api.diffFile(state.diff.fromCommit, state.diff.toCommit, info.path),
  viewedState: (info) => viewedState(viewedStore(), state.diff.repo, state.sel, info.path, info.sig),
  onViewed: markViewed,
  onCurrent: () => {
    updateCurrent();
    scheduleRoute();
  },
  onStale: () => {
    state.stale = true;
    updatePill();
  },
  onScroll,
});
const tree = createTreePanel({
  onOpen: openPath,
  loadAllFiles: allFiles,
  isViewed: (path) => pane.view(path)?.isViewed() ?? false,
});
const code = createCodeView({ onBack: () => closeFile({ push: true }) });
const finder = createFinder({
  loadItems: async () => {
    const changed = new Map(state.diff.files.map((f) => [f.path, f]));
    const paths = new Set([...(await allFiles()), ...changed.keys()]);
    return [...paths].map((path) => ({ path, changed: changed.get(path) || null }));
  },
  onPick: (item) => openPath(item.path, item.changed),
});
const keys = initKeys(
  {
    nextFile: () => pane.stepFile(1),
    prevFile: () => pane.stepFile(-1),
    nextHunk: () => pane.stepHunk(1),
    prevHunk: () => pane.stepHunk(-1),
    olderChange: () => stepChange(-1),
    newerChange: () => stepChange(1),
    finder: () => state.diff && finder.open(),
    viewed: () => {
      const v = pane.current();
      if (v) markViewed(v, !v.isViewed());
    },
    collapse: () => {
      const v = pane.current();
      if (v) v.setCollapsed(!v.isCollapsed());
    },
    expand: () => pane.current()?.toggleWhole(),
    unified: () => setView('unified'),
    split: () => setView('split'),
    wrap: () => view !== 'split' && setWrap(!wrapBox.checked),
    sidebar: sidebar.toggle,
    reload,
    escape: () => {
      if (state.open) closeFile({ push: true });
      else hideNotice();
    },
  },
  { blocked: () => finder.isOpen() },
);

// ---- view preferences ----

function applyView() {
  for (const b of viewButtons) b.setAttribute('aria-pressed', String(b.dataset.view === view));
  document.body.dataset.view = view;
  // Split rows hold both sides, so they must wrap; say so rather than
  // offering a switch that does nothing.
  wrapBox.disabled = view === 'split';
  wrapBox.parentElement.title = view === 'split' ? 'Split view always wraps long lines' : withKey('Wrap long lines', 'wrap');
}

function setView(next) {
  if (view === next) return;
  prefs.set('view', next);
  // The pane measures where the reader is before the layout changes.
  pane.rerender(() => {
    view = next;
    applyView();
  });
}

function setWrap(on) {
  prefs.set('wrap', on ? '1' : '0');
  pane.rerender(() => {
    wrapBox.checked = on;
    document.body.classList.toggle('wrap', on);
  });
}

for (const b of viewButtons) {
  b.title = withKey(b.dataset.view === 'split' ? 'Old and new side by side' : 'One column', b.dataset.view);
  b.addEventListener('click', () => setView(b.dataset.view));
}
wrapBox.addEventListener('change', () => setWrap(wrapBox.checked));
document.getElementById('reload').title = withKey('Snapshot the working copy and reload', 'reload');
document.getElementById('reload').addEventListener('click', reload);
document.getElementById('pill-reload').title = withKey('Reload now', 'reload');
document.getElementById('pill-reload').addEventListener('click', reload);
document.getElementById('sidebar-toggle').title = withKey('Show or hide the sidebar', 'sidebar');
document.getElementById('help').title = withKey('Keyboard shortcuts', 'help');
document.getElementById('help').addEventListener('click', keys.toggleHelp);

// ---- viewed marks ----

// Read fresh each time: another tab may have added marks.
const viewedStore = () => prefs.getJSON('viewed', {});

function markViewed(fileView, viewed) {
  // Stored against the diff the reader was shown (see fileview sig()).
  prefs.setJSON('viewed', setViewed(viewedStore(), state.diff.repo, state.sel, fileView.info.path, fileView.sig(), viewed));
  fileView.setViewed(viewed);
  fileView.setCollapsed(viewed);
  tree.refresh();
}

// ---- top bar ----

function renderSelection(diff) {
  const list = diff.changes;
  const parts = [];
  if (list.length === 1) {
    const c = list[0];
    const desc = firstLine(c.description);
    parts.push(changeIdEl(c));
    if (c.workingCopy) parts.push(h('span', { class: 'tag' }, '@'));
    for (const b of c.bookmarks) parts.push(h('span', { class: 'tag' }, b));
    if (c.conflict) parts.push(h('span', { class: 'tag warn' }, 'conflict'));
    if (c.divergent) parts.push(h('span', { class: 'tag warn', title: `Divergent change; showing commit ${c.commitId}` }, `divergent ${c.commitId.slice(0, 8)}`));
    parts.push(h('span', { class: desc ? 'desc' : 'desc none', title: c.description }, desc || '(no description)'));
    if (c.author.name || c.author.email) parts.push(h('span', { class: 'meta' }, c.author.name || c.author.email));
    document.title = `${desc || c.changeId.slice(0, 8)} · diffview`;
  } else {
    // jj lists newest first; show the range oldest → newest.
    const text = list.map((c) => `${c.changeId.slice(0, 8)}  ${firstLine(c.description) || '(no description)'}`).join('\n');
    parts.push(changeIdEl(list[list.length - 1]), '→', changeIdEl(list[0]));
    parts.push(h('span', { class: 'desc', title: text }, `${list.length} changes`));
    document.title = `${list.length} changes · diffview`;
  }
  selectionEl.replaceChildren(...parts);
  const n = diff.files.length;
  totalsEl.replaceChildren(
    `${n} file${n === 1 ? '' : 's'} `,
    h('span', { class: 'added' }, `+${diff.added}`),
    ' ',
    h('span', { class: 'removed' }, `−${diff.removed}`),
  );
}

function showNotice(text) {
  const close = h('button', { type: 'button', class: 'close', 'aria-label': 'Dismiss' }, '×');
  close.addEventListener('click', hideNotice);
  noticeEl.replaceChildren(h('span', {}, text), close);
  noticeEl.hidden = false;
}

function hideNotice() {
  noticeEl.hidden = true;
}

// ---- selection ----

// allFiles resolves to every path at the selection's newest change. It is
// fetched once per commit: a commit's tree never changes.
function allFiles() {
  const commit = state.diff.changes[0].commitId;
  if (!state.tree || state.tree.commit !== commit) {
    const entry = { commit, promise: api.tree(commit).then((r) => r.files) };
    entry.promise.catch(() => {
      if (state.tree === entry) state.tree = null; // let the next ask retry
    });
    state.tree = entry;
  }
  return state.tree.promise;
}

// select shows the diff of `sel` ({from, to} revsets; null = the server's
// initial selection). Options:
//   push      add a history entry (a deliberate change of selection)
//   inline    on failure keep what is shown and explain in the change list
//   keep      same selection reloaded: keep collapsed files and expansions
//   position  where to scroll once drawn (see diffpane goTo)
//   open      an unchanged file to show on top; openTop / openLine place it
// Resolves true if the selection is now shown.
async function select(sel, opts = {}) {
  const { push = false, inline = false, keep = false, position = null, open = null, fallback = false } = opts;
  if (push) flushRoute();
  const mine = ++selectSeq;
  settling++;
  document.body.classList.add('loading');
  try {
    let diff;
    try {
      diff = await api.diff(sel?.from, sel?.to);
    } catch (err) {
      if (mine !== selectSeq) return false;
      if (err.status === 404 && !fallback) {
        // The change is gone (abandoned, or its id was never valid here).
        // Without `sel` it is the one diffview was started with.
        let what = 'The change diffview was started with';
        if (sel) what = sel.from === sel.to ? `Change ${sel.from.slice(0, 12)}` : `The range ${sel.from.slice(0, 12)} → ${sel.to.slice(0, 12)}`;
        showNotice(`${what} no longer exists in this repository (abandoned?). Showing the working copy (@) instead.`);
        return await select({ from: '@', to: '@' }, { fallback: true, open });
      }
      if (inline) {
        changes.showMessage(`${err.message} The selection is unchanged.`);
        return false;
      }
      state.sel = null;
      state.diff = null;
      selectionEl.replaceChildren();
      totalsEl.replaceChildren();
      closeFile();
      pane.showMessage(err.message, true);
      return false;
    }
    if (mine !== selectSeq) return false;

    changes.showMessage('');
    // The notice explains a fallback; any later successful load, a reload
    // included, makes it old news.
    if (!fallback) hideNotice();
    state.sel = selectionOf(diff.changes);
    state.diff = diff;
    state.stale = false;
    const ids = diff.changes.map(changeRef);
    if (state.sel.from === state.sel.to || !ids.includes(state.anchorId)) state.anchorId = state.sel.from;

    renderSelection(diff);
    pane.show(diff, { keepState: keep });
    changes.setSelected(ids);
    tree.setDiff(diff, state.tree?.commit === diff.changes[0].commitId);

    if (open) {
      if (!keep) {
        // A different diff: there is no earlier scroll position to return to.
        state.open = null;
        mainEl.scrollTop = 0;
      }
      await openFile(open, { line: opts.openLine, top: opts.openTop });
    } else {
      closeFile();
      if (!position || !(await pane.goTo(position))) pane.goTop();
    }
    if (mine !== selectSeq) return false;
    router[push ? 'push' : 'replace'](currentRoute());
    updateCurrent();
    return true;
  } finally {
    settling--;
    if (mine === selectSeq) document.body.classList.remove('loading');
  }
}

async function pick(id, { extend = false } = {}) {
  if (extend && state.sel) {
    const range = rangeBetween(changes.changes, state.anchorId || state.sel.to, id);
    if (range) await select(range, { push: true, inline: true });
    return;
  }
  state.anchorId = id;
  await select({ from: id, to: id }, { push: true });
}

function stepChange(dir) {
  if (!state.sel) return;
  const id = step(changes.changes, state.sel, dir);
  if (id) pick(id);
}

// ---- unchanged files ----

// openPath is what the tree and the finder call: changed files are shown
// in the diff, unchanged ones in the code view.
async function openPath(path, info) {
  if (!state.diff) return;
  if (!info) {
    await openFile(path, { push: true });
    return;
  }
  const wasOpen = Boolean(state.open);
  if (wasOpen) flushRoute();
  closeFile();
  await pane.goTo({ path });
  if (wasOpen) router.push(currentRoute());
  updateCurrent();
}

async function openFile(path, { push = false, line = null, top = null } = {}) {
  if (push) flushRoute();
  if (!state.open) diffScroll = mainEl.scrollTop;
  state.open = path;
  filesEl.hidden = true;
  settling++;
  try {
    const shown = code.show(state.diff.changes[0].commitId, path);
    mainEl.scrollTop = 0;
    // Unfold the tree down to the file: it was asked for by name.
    tree.setCurrent(path, { reveal: true });
    if (push) router.push(currentRoute());
    if (!(await shown) || state.open !== path) return;
    const row = line ? code.rowAt(line) : null;
    if (top !== null) mainEl.scrollTop = top;
    else if (row) mainEl.scrollTop += row.getBoundingClientRect().top - codeLine();
  } finally {
    settling--;
  }
}

function closeFile({ push = false } = {}) {
  if (!state.open) return;
  if (push) flushRoute();
  state.open = null;
  code.hide();
  filesEl.hidden = false;
  mainEl.scrollTop = diffScroll;
  if (push) router.push(currentRoute());
  updateCurrent();
}

// codeLine is the viewport y just below the code view's sticky header.
const codeLine = () => mainEl.getBoundingClientRect().top + (code.header?.offsetHeight || 0);

// ---- URL ----

function currentRoute() {
  const route = { from: state.sel?.from ?? null, to: state.sel?.to ?? null, open: state.open, file: null, side: null, line: null, log: logRevset || null };
  if (state.open) {
    const line = mainEl.scrollTop > 0 ? code.topLine(codeLine()) : null;
    if (line) Object.assign(route, { side: 'new', line });
  } else {
    const pos = pane.position();
    if (pos) Object.assign(route, { file: pos.path, side: pos.side ?? null, line: pos.line ?? null });
  }
  return route;
}

function writeRoute(push) {
  if (!state.sel) return;
  router[push ? 'push' : 'replace'](currentRoute());
}

// flushRoute writes a pending position update now, so that the history
// entry about to be left remembers where the reader was.
function flushRoute() {
  if (!routeTimer) return;
  clearTimeout(routeTimer);
  routeTimer = null;
  if (!settling) writeRoute(false);
}

function updateCurrent() {
  tree.setCurrent(state.open || pane.current()?.info.path || null);
}

// scheduleRoute updates the URL's position shortly. Scrolling must not
// flood the history API: one replace once it pauses.
function scheduleRoute() {
  if (settling) return;
  clearTimeout(routeTimer);
  routeTimer = setTimeout(() => {
    routeTimer = null;
    if (!settling) writeRoute(false);
  }, 300);
}

function onScroll() {
  scheduleRoute();
}

// onNavigate applies a route the browser moved to (back, forward, an
// edited or pasted hash).
async function onNavigate(route) {
  clearTimeout(routeTimer);
  routeTimer = null;
  // Awaited: applying the route ends by writing the URL back, and that
  // must name the list this route asked for, not the one being replaced.
  logRevset = route.log || '';
  if (logRevset !== changes.revset && !(await changes.load(logRevset))) logRevset = changes.revset;
  const sel = route.from ? { from: route.from, to: route.to } : null;
  const position = route.file ? { path: route.file, side: route.side || 'new', line: route.line, offset: 0 } : null;
  if (!sel || !state.sel || !sameSelection(sel, state.sel)) {
    await select(sel, { position, open: route.open, openLine: route.line });
    return;
  }
  settling++;
  try {
    if (route.open) {
      await openFile(route.open, { line: route.line });
    } else {
      closeFile();
      // A route that names no file means the top, first file current.
      if (!position || !(await pane.goTo(position))) pane.goTop();
    }
  } finally {
    settling--;
  }
  updateCurrent();
}

// ---- live refresh ----

// The pill shows while the repo is somewhere other than where this page
// loaded it: a newer operation, or tracked files touched on disk since.
function updatePill() {
  const { loaded, latest } = state;
  const moved = Boolean(loaded && latest && (latest.opId !== loaded.opId || latest.wc !== loaded.wc));
  pillEl.hidden = reloading || !(moved || state.stale);
}

function onRepoState(next) {
  if (staleOps.has(next.opId)) return;
  seenOps.add(next.opId);
  state.latest = next;
  if (!state.loaded) state.loaded = next;
  updatePill();
}

// snapshot records the working copy and notes the operation the page is
// about to load at. A failure (say, a stale working copy) must not hide
// the committed changes, so it is only logged.
async function snapshot() {
  try {
    const now = await api.refresh();
    // The event stream reports this state up to a poll later, and may
    // still deliver an older one: neither must look as if the repo had
    // moved on after the reload just done.
    staleOps = new Set(seenOps);
    staleOps.delete(now.opId);
    seenOps.add(now.opId);
    state.loaded = state.latest = { opId: now.opId, wc: now.wc || '' };
  } catch (err) {
    console.warn('snapshot failed:', err.message);
    state.loaded = state.latest;
  }
}

// reload re-reads everything from the repository and puts the reader back
// where they were: same selection (by change id), position, expansions.
async function reload() {
  if (reloading) return;
  reloading = true;
  updatePill();
  flushRoute();
  try {
    const open = state.open;
    const position = open ? null : pane.position();
    const openTop = open ? mainEl.scrollTop : null;
    await snapshot();
    await Promise.all([
      changes.load(),
      select(state.sel, { keep: Boolean(state.sel), position, open, openTop }),
    ]);
    // select marked the rows of the old list; the new one needs it again.
    if (state.diff) changes.setSelected(state.diff.changes.map(changeRef));
  } finally {
    reloading = false;
    updatePill();
  }
}

// ---- start ----

async function start() {
  applyView();
  setWrap(prefs.get('wrap', '0') === '1');
  pane.showMessage('Loading…');
  const route = router.read();
  // Snapshot before anything is read, or the list and the diff could show
  // the working copy as it was before the last edits.
  await snapshot();
  logRevset = route.log || '';
  const listed = changes.load(logRevset).then(async (ok) => {
    if (ok || !route.log) return;
    logRevset = '';
    // A revset from a pasted link that this repo rejects: fall back to the
    // default list rather than an empty panel.
    const why = changes.lastError;
    await changes.load('');
    changes.showError(`The revset in the link was rejected; showing the default log instead.\n${route.log}\n\n${why}`);
  });
  const position = route.file ? { path: route.file, side: route.side || 'new', line: route.line, offset: 0 } : null;
  await select(route.from ? { from: route.from, to: route.to } : null, { position, open: route.open, openLine: route.line });
  await listed;
  writeRoute(false); // in case the revset from the link was dropped
  if (state.diff) changes.setSelected(state.diff.changes.map(changeRef));
  watchRepo(onRepoState);
}

start();
