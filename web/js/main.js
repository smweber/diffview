import { api } from './api.js';
import { h } from './dom.js';
import { createFileView } from './fileview.js';

const filesEl = document.getElementById('files');
const mainEl = document.getElementById('main');
const selectionEl = document.getElementById('selection');
const totalsEl = document.getElementById('totals');
const wrapBox = document.getElementById('wrap');
const viewButtons = [...document.querySelectorAll('button[data-view]')];

// View preferences are per-browser conveniences; everything else is derived
// from the server on each load.
const prefs = {
  get(key, fallback) {
    try {
      return localStorage.getItem('diffview.' + key) ?? fallback;
    } catch {
      return fallback;
    }
  },
  set(key, value) {
    try {
      localStorage.setItem('diffview.' + key, value);
    } catch {
      // storage unavailable: the choice just lasts for this page
    }
  },
};

let view = prefs.get('view', 'unified') === 'split' ? 'split' : 'unified';
let views = []; // file views of the current diff
let observer = null;

function applyView() {
  for (const b of viewButtons) b.setAttribute('aria-pressed', String(b.dataset.view === view));
  document.body.dataset.view = view;
  // Split rows hold both sides, so they must wrap; say so rather than
  // offering a switch that does nothing.
  wrapBox.disabled = view === 'split';
  wrapBox.parentElement.title = view === 'split' ? 'Split view always wraps long lines' : '';
}

function applyWrap(on) {
  wrapBox.checked = on;
  document.body.classList.toggle('wrap', on);
}

for (const b of viewButtons) {
  b.addEventListener('click', () => {
    if (view === b.dataset.view) return;
    view = b.dataset.view;
    prefs.set('view', view);
    applyView();
    for (const v of views) v.render();
  });
}
wrapBox.addEventListener('change', () => {
  prefs.set('wrap', wrapBox.checked ? '1' : '0');
  applyWrap(wrapBox.checked);
});
document.getElementById('reload').addEventListener('click', () => load());

function shortId(change) {
  const id = change.changeId.slice(0, Math.max(8, change.changePrefix.length));
  const prefix = change.changePrefix.slice(0, id.length);
  return h('span', { class: 'chg-id', title: change.changeId }, h('b', {}, prefix), id.slice(prefix.length));
}

function firstLine(text) {
  return text.split('\n')[0];
}

function renderSelection(diff) {
  const changes = diff.changes;
  const parts = [];
  if (changes.length === 1) {
    const c = changes[0];
    const desc = firstLine(c.description);
    parts.push(shortId(c));
    if (c.workingCopy) parts.push(h('span', { class: 'tag' }, '@'));
    for (const b of c.bookmarks) parts.push(h('span', { class: 'tag' }, b));
    if (c.conflict) parts.push(h('span', { class: 'tag warn' }, 'conflict'));
    parts.push(h('span', { class: desc ? 'desc' : 'desc none', title: c.description }, desc || '(no description)'));
    if (c.author.name || c.author.email) parts.push(h('span', { class: 'meta' }, c.author.name || c.author.email));
    document.title = `${desc || c.changeId.slice(0, 8)} · diffview`;
  } else if (changes.length > 1) {
    // jj lists newest first; show the range oldest → newest.
    const newest = changes[0];
    const oldest = changes[changes.length - 1];
    const list = changes.map((c) => `${c.changeId.slice(0, 8)}  ${firstLine(c.description) || '(no description)'}`).join('\n');
    parts.push(shortId(oldest), '→', shortId(newest));
    parts.push(h('span', { class: 'desc', title: list }, `${changes.length} changes`));
    document.title = `${changes.length} changes · diffview`;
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

function renderFiles(diff) {
  if (observer) observer.disconnect();
  // Load a file's rows shortly before it scrolls into view.
  observer = new IntersectionObserver(
    (entries) => {
      for (const entry of entries) {
        if (!entry.isIntersecting) continue;
        observer.unobserve(entry.target);
        views.find((v) => v.el === entry.target)?.load();
      }
    },
    { root: mainEl, rootMargin: '1000px 0px' },
  );
  views = diff.files.map((info) =>
    createFileView(info, {
      fetchRows: () => api.diffFile(diff.from, diff.to, info.path),
      getView: () => view,
    }),
  );
  if (views.length === 0) {
    filesEl.replaceChildren(h('div', { class: 'message' }, 'No changes in this selection.'));
    return;
  }
  filesEl.replaceChildren(...views.map((v) => v.el));
  for (const v of views) observer.observe(v.el);
}

async function load() {
  filesEl.replaceChildren(h('div', { class: 'message' }, 'Loading…'));
  try {
    // One snapshot per load, so uncommitted edits are visible; a failure
    // here (e.g. a stale working copy) should not hide the committed diff.
    await api.refresh().catch((err) => console.warn('snapshot failed:', err.message));
    const diff = await api.diff();
    renderSelection(diff);
    renderFiles(diff);
    mainEl.scrollTop = 0;
  } catch (err) {
    selectionEl.replaceChildren();
    totalsEl.replaceChildren();
    filesEl.replaceChildren(h('div', { class: 'message error' }, err.message));
  }
}

applyView();
applyWrap(prefs.get('wrap', '0') === '1');
load();
