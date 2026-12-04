// Wires the page together: which selection is shown, the URL, reloading,
// and the shortcuts. The parts live in their own modules.
import { api, checkServer, serverEvents } from './api.js';
import { changeIdEl, createChangesPanel } from './changes.js';
import { createCodeView } from './codeview.js';
import { createComments } from './comments.js';
import { createDiffPane } from './diffpane.js';
import { h } from './dom.js';
import { watchRepo } from './events.js';
import { createFinder } from './finder.js';
import { changeRef, firstLine } from './format.js';
import { sameSelection } from './hash.js';
import { initKeys, withKey } from './help.js';
import { createNav } from './nav.js';
import { prefs } from './prefs.js';
import { rangeBetween, selectionOf, step } from './range.js';
import { createReviewPanel } from './reviewpanel.js';
import { createRouter } from './router.js';
import { initSidebar } from './sidebar.js';
import { navTarget } from './symbols.js';
import { confirmDialog, showText, toast } from './toast.js';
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
  open: null, // path of the file shown in the code view instead of the diff
  openRev: null, // the commit it is shown at, when not the selection's newest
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
// The review: comments drawn into the files, and the drawer listing them.
const comments = createComments({
  onChange: () => {
    review.render();
    tree.refresh();
  },
});
const review = createReviewPanel({
  comments,
  fileOrder: () => (state.diff ? state.diff.files.map((f) => f.path) : []),
  onJump: jumpToComment,
  onJumpDraft: jumpToDraft,
  serverGone: () => serverGone,
});
const pane = createDiffPane({
  comments,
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
  commentCount: (path) => comments.countFor(path),
});
const code = createCodeView({ onBack: () => closeFile({ push: true }), comments });
const finder = createFinder({
  loadItems: async () => {
    const changed = new Map(state.diff.files.map((f) => [f.path, f]));
    const paths = new Set([...(await allFiles()), ...changed.keys()]);
    return [...paths].map((path) => ({ path, changed: changed.get(path) || null }));
  },
  onPick: (item) => openPath(item.path, item.changed),
});
// Symbol navigation: Ctrl/Cmd+click or `d` on a name (nav.js).
const nav = createNav({
  locate: locateCell,
  goTo: goToPlace,
  enabled: () => Boolean(state.diff) && !finder.isOpen() && !comments.review.finished && !serverGone,
});
const keys = initKeys(
  {
    nextFile: () => pane.stepFile(1),
    prevFile: () => pane.stepFile(-1),
    nextHunk: () => stepHunk(1),
    prevHunk: () => stepHunk(-1),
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
    comment: startComment,
    definition: nav.act,
    review: review.toggle,
    unified: () => setView('unified'),
    split: () => setView('split'),
    wrap: () => view !== 'split' && setWrap(!wrapBox.checked),
    sidebar: sidebar.toggle,
    reload,
    escape: () => {
      if (nav.closePopover()) return;
      if (nav.isOpen()) nav.close();
      else if (state.open) closeFile({ push: true });
      else hideNotice();
    },
  },
  { blocked: () => finder.isOpen() || comments.review.finished || serverGone, scroller: mainEl },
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

// ---- comments ----

// stepHunk is n / p; afterwards the URL names the change block gone to
// (its first line), as it names the top line after scrolling.
async function stepHunk(dir) {
  await pane.stepHunk(dir);
  const at = pane.focusedLine({ first: true });
  if (!at || state.open) return;
  pinRoute({ file: at.path, side: at.side, line: at.line });
}

// pinRoute writes a position into the URL (replacing the entry) and keeps
// the scrolling that led there from rewriting it a moment later.
function pinRoute(position) {
  clearTimeout(routeTimer);
  routeTimer = null;
  router.replace({ ...currentRoute(), ...position });
  settling++;
  setTimeout(() => settling--, 400);
}

// The server stopped answering: diffview has exited (a --wait review was
// finished from another tab while this one was hidden, or it was stopped).
// Nothing in the page works without it, so say that, once, instead of a
// "Failed to fetch" under every button.
let serverGone = false;
let events = null; // the event stream: {stop}
function showGone() {
  if (serverGone || comments.review.finished) return;
  serverGone = true;
  if (events) events.stop(); // no reconnecting behind the notice
  // Behind the notice nothing may go on claiming that an agent is waiting
  // or offer to send, save or delete anything.
  comments.setGone(true);
  const retry = h('button', { type: 'button', class: 'primary' }, 'Try again');
  const waited = Boolean(comments.review.wait);
  const overlay = h('div', { class: 'overlay review-sent', role: 'alertdialog', 'aria-label': 'diffview is not running' },
    h('div', { class: 'review-sent-box' },
      h('h2', {}, stoppedHere ? 'diffview has stopped' : waited ? 'diffview has exited' : 'diffview is not running'),
      h('p', {}, stoppedHere
        ? 'You can close this tab. To look again, start diffview in the same repository, then try again. Saved comments are on disk.'
        : waited
        ? 'This review was finished (from another tab), or diffview was stopped. You can close this tab. If diffview was started again on the same address, try again.'
        : 'The server behind this page does not answer: it was stopped. Start diffview again in the same repository, then try again. Saved comments are on disk; text still in an open editor is kept by this browser.'),
      h('div', { class: 'review-sent-actions' }, retry)));
  retry.addEventListener('click', async () => {
    retry.disabled = true;
    try {
      await api.review();
      location.reload(); // it is back: start from a clean slate
    } catch {
      retry.disabled = false;
    }
  });
  document.body.append(overlay);
  retry.focus();
}
serverEvents.gone = showGone;
serverEvents.finished = () => comments.markFinished();
// A hidden tab holds no event stream: on coming back, ask.
document.addEventListener('visibilitychange', () => {
  if (!document.hidden && !serverGone) comments.check();
});

// startComment is `c`: on the line under the pointer, else on the last
// line of the change block n/p last went to.
function startComment() {
  if (!state.diff || comments.commentAtPointer()) return;
  const at = state.open ? null : pane.focusedLine();
  if (at && comments.commentAt(at.path, at.side, at.line)) return;
  toast('Point at a line and press c, or click its line number, to comment');
}

// jumpToComment shows a comment where it sits: in another selection if it
// was made there, in the diff, or — for a file the selection does not
// change — in the code view.
async function jumpToComment({ comment, placement }) {
  let c = comment;
  let p = placement;
  if (p.status === 'elsewhere') {
    if (!(await select({ from: c.from, to: c.to }, { push: true }))) return;
    // Where it is in that selection is the server's to say.
    await comments.settled();
    c = comments.find(c.id);
    if (!c) return;
    p = comments.placementOf(c);
    // The change it was made on is gone (select fell back to @).
    if (p.status === 'elsewhere' || p.status === 'pending') return;
  }
  const path = p.path || c.path;
  if (state.diff.files.some((f) => f.path === path)) {
    const wasOpen = Boolean(state.open);
    if (wasOpen) flushRoute();
    closeFile();
    // Leave a few lines of the code above the comment in view.
    await pane.goTo({ path, side: c.side, line: p.line || null, offset: 3 * 20 });
    if (wasOpen) router.push(currentRoute());
  } else if (c.side !== 'old') {
    await openFile(path, { push: state.open !== path, line: p.line ? Math.max(1, p.line - 3) : null });
  } else {
    toast('This comment is on lines that are not part of the selection shown');
    return;
  }
  updateCurrent();
  comments.flash(c.id);
  // The link names the comment's own line, not whatever row ended up at
  // the top of the pane; the scrolling just done must not rewrite it.
  if (p.line) pinRoute({ ...(state.open ? {} : { file: path }), side: c.side, line: p.line });
}

// jumpToDraft goes to an unsaved draft that is not on screen: to the
// selection it was written in. If its code is not there any more (the
// change was rewritten and the lines cannot be found), the text is at
// least shown, to be copied into a new comment.
async function jumpToDraft(draft) {
  if (draft.from && draft.to && (!state.sel || draft.from !== state.sel.from || draft.to !== state.sel.to)) {
    await select({ from: draft.from, to: draft.to }, { push: true });
  }
  if (draft.path && state.diff && state.diff.files.some((f) => f.path === draft.path)) {
    closeFile();
    await pane.goTo({ path: draft.path });
    await pane.view(draft.path)?.load();
  }
  if (comments.showDraft(draft.key)) return;
  await showText('Unsaved comment', draft.text, 'The code this draft was written on is not shown any more (the change was rewritten, or is gone). Copy the text into a new comment, then discard the draft.');
}

// ---- symbol navigation ----

// The commit each side of the diff shows: the new side is the selection's
// newest commit; the old side is the first parent of its oldest (for a
// merge the diff's old side mixes several parents — the first stands in).
const newCommit = () => state.diff.changes[0].commitId;
const oldCommit = () => state.diff.changes[state.diff.changes.length - 1].parents[0] || null;

// locateCell says which line of which file at which commit a code cell
// shows: {rev, path, line}, or null.
function locateCell(cell) {
  if (!state.diff) return null;
  const section = cell.closest('section.file');
  const tr = cell.closest('tr');
  if (!section || !tr) return null;
  if (section.classList.contains('plain')) {
    const shown = code.shown;
    return shown ? { rev: shown.rev, path: shown.path, line: Number(cell.dataset.row) + 1 } : null;
  }
  const view = pane.view(section.dataset.path);
  const side = cell.dataset.side === 'old' ? 'old' : 'new';
  const line = Number(tr.querySelector(`td.ln.${side}`)?.dataset.line);
  if (!view || !line) return null;
  if (side === 'new') return { rev: newCommit(), path: view.info.path, line };
  return { rev: oldCommit(), path: view.info.oldPath || view.info.path, line };
}

// goToPlace shows line `line` of `path` as it is at commit `rev`: in the
// diff if the diff on screen has that line (either side), otherwise in the
// code view at that commit. Either way it is a new history entry, and the
// entry left behind remembers where the reader was, so Back returns there.
async function goToPlace({ rev, path, line }) {
  if (!state.diff) return;
  const target = navTarget({ rev, path }, { toCommit: newCommit(), oldCommit: oldCommit(), files: state.diff.files });
  // The position being left, exactly as it is now.
  clearTimeout(routeTimer);
  routeTimer = null;
  if (!settling) writeRoute(false);
  let cells = [];
  if (target.kind === 'diff') {
    closeFile();
    // A few lines of what is above the target stay in view.
    if (!(await pane.goTo({ path: target.path, side: target.side, line, offset: 3 * 20 }))) return;
    clearTimeout(routeTimer);
    routeTimer = null;
    router.push({ ...currentRoute(), file: target.path, side: target.side, line });
    // The scrolling just done must not rewrite the entry just made.
    settling++;
    setTimeout(() => settling--, 400);
    const ln = filesEl.querySelector(`section.file[data-path="${CSS.escape(target.path)}"] td.ln.${target.side}[data-line="${line}"]`);
    const tr = ln && ln.closest('tr');
    // In the unified table an unchanged line has one code cell for both sides.
    if (tr) cells = [tr.querySelector(`td.code.${target.side}`) || tr.querySelector('td.code')];
  } else {
    await openFile(path, { push: true, line: Math.max(1, line - 3), rev, reuse: true });
    if (state.open !== path) return;
    writeRoute(false); // now that it is scrolled: the entry names the line
    cells = [code.rowAt(line)?.querySelector('td.code')];
  }
  updateCurrent();
  for (const cell of cells) {
    if (!cell) continue;
    cell.classList.remove('nav-target');
    void cell.offsetWidth; // restart the animation on a second visit
    cell.classList.add('nav-target');
    setTimeout(() => cell.classList.remove('nav-target'), 2500);
  }
}

// ---- top bar ----

// The repository, from /api/info: with several diffviews open, the tabs and
// the top bar say which is which.
let repoName = '';
const repoEl = document.getElementById('repo');
const stopBtn = document.getElementById('stop');
let lastTitle = 'diffview';
function setTitle(what) {
  lastTitle = what;
  document.title = [repoName, what, 'diffview'].filter(Boolean).join(' · ');
}
async function loadInfo() {
  let info;
  try {
    info = await api.info();
  } catch {
    return; // the page works without it; a gone server is shown elsewhere
  }
  repoName = info.name;
  // The mark keeps a leading "~/" at the start under the rtl ellipsis.
  repoEl.textContent = '\u200e' + info.path;
  repoEl.title = info.root;
  repoEl.hidden = false;
  stopBtn.hidden = !info.quit;
  setTitle(lastTitle === 'diffview' ? '' : lastTitle);
}

// Stop: the server exits. Saved comments are on disk already; the overlay
// that follows says the page is done.
let stoppedHere = false;
stopBtn.addEventListener('click', async () => {
  const ok = await confirmDialog('Stop diffview?',
    'The server exits and this page stops working. Saved comments are kept on disk for the next run.',
    { confirm: 'Stop', danger: true });
  if (!ok) return;
  stoppedHere = true;
  try {
    await api.quit();
  } catch (err) {
    if (!err.offline) {
      stoppedHere = false;
      toast(`Could not stop diffview: ${err.message}`);
      return;
    }
  }
  showGone();
});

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
    setTitle(desc || c.changeId.slice(0, 8));
  } else {
    // jj lists newest first; show the range oldest → newest.
    const text = list.map((c) => `${c.changeId.slice(0, 8)}  ${firstLine(c.description) || '(no description)'}`).join('\n');
    parts.push(changeIdEl(list[list.length - 1]), '→', changeIdEl(list[0]));
    parts.push(h('span', { class: 'desc', title: text }, `${list.length} changes`));
    setTitle(`${list.length} changes`);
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
  // What the symbol panel lists is about the revision it was asked in.
  if (!keep) nav.close();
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
        return await select({ from: '@', to: '@' }, { fallback: true, open, openRev: opts.openRev });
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
    // Before the file views are made: they draw their comments as they load.
    comments.setContext(diff, state.sel);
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
      await openFile(open, { line: opts.openLine, top: opts.openTop, rev: opts.openRev });
    } else {
      closeFile();
      if (!position || !(await pane.goTo(position))) pane.goTop();
    }
    if (mine !== selectSeq) return false;
    router[push ? 'push' : 'replace'](currentRoute());
    updateCurrent();
    review.render();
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

// openFile shows a file in the code view: at the selection's newest commit
// or, with `rev`, at another one (then without comments). `line` is the
// line to put under the header, `top` a scroll position to restore. With
// `reuse`, a file that is already shown at that commit is only scrolled.
async function openFile(path, { push = false, line = null, top = null, rev = null, reuse = false } = {}) {
  if (push) flushRoute();
  const commit = rev || newCommit();
  const same = reuse && state.open === path && code.loaded && code.shown?.rev === commit;
  if (!state.open) diffScroll = mainEl.scrollTop;
  state.open = path;
  state.openRev = commit === newCommit() ? null : commit;
  filesEl.hidden = true;
  settling++;
  try {
    const place = () => {
      const row = line ? code.rowAt(line) : null;
      if (top !== null) mainEl.scrollTop = top;
      else if (row) mainEl.scrollTop += row.getBoundingClientRect().top - codeLine();
      else mainEl.scrollTop = 0;
    };
    if (same) {
      place();
      if (push) router.push(currentRoute());
      return;
    }
    const shown = code.show(commit, path, { other: Boolean(state.openRev) });
    mainEl.scrollTop = 0;
    // Unfold the tree down to the file: it was asked for by name. (The
    // tree lists the newest commit; a file of another one may not be in it.)
    if (state.openRev) tree.setCurrent(path);
    else tree.setCurrent(path, { reveal: true });
    if (push) router.push(currentRoute());
    if (!(await shown) || state.open !== path) return;
    place();
  } finally {
    settling--;
  }
}

function closeFile({ push = false } = {}) {
  if (!state.open) return;
  if (push) flushRoute();
  state.open = null;
  state.openRev = null;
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
  const route = { from: state.sel?.from ?? null, to: state.sel?.to ?? null, open: state.open, rev: state.open ? state.openRev : null, file: null, side: null, line: null, log: logRevset || null };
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
    await select(sel, { position, open: route.open, openLine: route.line, openRev: route.rev });
    return;
  }
  settling++;
  try {
    if (route.open) {
      await openFile(route.open, { line: route.line, rev: route.rev, reuse: true });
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
    const openRev = state.openRev;
    const position = open ? null : pane.position();
    const openTop = open ? mainEl.scrollTop : null;
    await snapshot();
    await Promise.all([
      changes.load(),
      select(state.sel, { keep: Boolean(state.sel), position, open, openTop, openRev }),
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
  loadInfo(); // not awaited: nothing below needs it
  applyView();
  setWrap(prefs.get('wrap', '0') === '1');
  pane.showMessage('Loading…');
  const route = router.read();
  // Snapshot before anything is read, or the list and the diff could show
  // the working copy as it was before the last edits.
  await snapshot();
  // Not awaited: the comments are drawn into whatever is on screen when
  // they arrive.
  comments.reload();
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
  await select(route.from ? { from: route.from, to: route.to } : null, { position, open: route.open, openLine: route.line, openRev: route.rev });
  await listed;
  writeRoute(false); // in case the revset from the link was dropped
  if (state.diff) changes.setSelected(state.diff.changes.map(changeRef));
  events = watchRepo(onRepoState, ({ finished }) => {
    // The review changed in another tab, or was handed over from one.
    if (finished) comments.markFinished();
    else comments.reload();
  }, () => {
    // The stream broke: the server may have exited. Ask it (checkServer
    // shows the notice only if nothing answers and the page is not being
    // left), rather than wait for the reader's next click to find out.
    if (!serverGone) checkServer();
  });
}

start();
