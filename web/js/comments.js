// The review being written: the comments (kept by the server in
// .jj/diffview/comments.json), unsaved drafts (localStorage), and everything
// drawn for them inside a file — gutter marks, the cards under commented
// lines, the editors. Where a saved comment shows is decided by the server
// (each comes with its `placement` in the selection on screen); only
// unsaved drafts are placed here (placeDraft in anchor.js).
//
// A file view (fileview.js, codeview.js) takes part by attaching a "host":
//   el, header, body   its section.file, .file-header and .file-body
//   path, sig, plain   plain: the code view (one number column, new side only)
//   loaded()           the rows are there
//   lines(side)        that side's text, one string per line ([] if none)
//   trFor(side, line)  the rendered <tr> of a line, or null (hidden, absent)
//   toNew(oldLine)     the new line number of an unchanged old line, else 0
//   split()            the table is side by side
//   refresh()          redraw what is needed after the comments changed
//   reveal()           un-collapse the file
// and gets back {button, count, required(), hold(), decorate()}: two header
// elements, the lines that must not be hidden in a collapsed run, a call to
// make before the host replaces its body (so a focused editor keeps the
// caret), and the call that (re)draws the comments into the current table.
import { lineLabel, makeQuote, placeDraft, selectionContext, sideCommit } from './anchor.js';
import { api } from './api.js';
import { h } from './dom.js';
import { draftKey, draftsFor, dropDraft, heldBy, putDraft } from './drafts.js';
import { relativeAge } from './format.js';
import { prefs } from './prefs.js';
import { alertDialog, confirmDialog, toast } from './toast.js';

const OVERALL_SAVE_MS = 600;

// createComments returns the controller.
//   onChange()          comments, drafts or their placement changed
export function createComments({ onChange = () => {} } = {}) {
  let ctx = null; // selectionContext of the selection on screen (+ files)
  let list = []; // saved comments, as the server has them, each with .placement
  let placedFor = null; // ctxKey of the selection those placements are for
  let seq = 0; // fetches of the list; only the newest may answer
  let settled = Promise.resolve(); // the fetch in flight
  let review = { body: '', wait: false, finished: false, warning: '' };
  let gone = false; // the server stopped answering (main.js says so)
  let loaded = false; // the first fetch has answered
  let draftsRestored = false;
  const editors = new Map(); // draft key -> {key, draft, el, ta, ...}
  const hosts = new Set();
  let hover = null; // {host, side, line}: the line under the pointer
  let drag = null; // {host, side, from, to}: a range being dragged out
  let lastNew = null; // key of the newest line draft, for shift-click
  let overallTimer = null;
  let overallDirty = false;

  // ---- storage of drafts ----

  const draftStore = () => prefs.getJSON('drafts', {});

  // This tab, for the claim a focused editor puts on its draft.
  const tabId = Math.random().toString(36).slice(2) + Date.now().toString(36);

  // persist writes a draft to localStorage; `mine` also (re)states that
  // this tab is in its editor (see drafts.js: owner, seen).
  function persist(draft, mine = false) {
    if (!ctx) return;
    const record = { ...draft, owner: mine ? tabId : null, seen: mine ? Date.now() : 0 };
    prefs.setJSON('drafts', putDraft(draftStore(), ctx.repo, record));
  }

  const storedDraft = (key) => (ctx ? draftsFor(draftStore(), ctx.repo).find((d) => d.key === key) || null : null);

  function forget(key) {
    if (!ctx) return;
    prefs.setJSON('drafts', dropDraft(draftStore(), ctx.repo, key));
  }

  // restoreDrafts reopens the editors a reload closed. Once: afterwards the
  // editors themselves are the truth.
  function restoreDrafts() {
    if (draftsRestored || !ctx || !loaded) return;
    draftsRestored = true;
    for (const draft of draftsFor(draftStore(), ctx.repo)) {
      if (draft.kind === 'review') {
        // Typed but not yet saved when the page went away.
        if (draft.text !== review.body) setOverall(draft.text);
        continue;
      }
      if (draft.kind === 'edit' && !list.some((c) => c.id === draft.id)) {
        forget(draft.key); // the comment is gone
        continue;
      }
      if (draft.kind !== 'edit' && (typeof draft.path !== 'string' || !draft.from || !draft.to)) continue;
      if (draft.text.trim() === '') continue; // only a claim, of a tab that is gone
      if (!editors.has(draft.key)) makeEditor(draft);
    }
    syncDrafts();
  }

  // frozen: nothing can be saved any more — the review was handed over, or
  // the server is gone.
  const frozen = () => Boolean(review.finished) || gone;
  // canSave says whether an editor's Save button works right now.
  const canSave = (ed) => !frozen() && !ed.locked && !ed.busy && ed.ta.value.trim() !== '';

  // setLocked shows an editor read-only while another tab is typing in the
  // same draft, and gives it back when that tab stops.
  function setLocked(ed, locked) {
    if (ed.locked === locked) return;
    ed.locked = locked;
    ed.ta.readOnly = locked;
    ed.lock.hidden = !locked;
    ed.el.classList.toggle('cmt-locked', locked);
    // Not this tab's to save, and not this tab's to throw away either.
    ed.cancel.disabled = locked;
    ed.save.disabled = !canSave(ed);
  }

  // syncDrafts follows what other tabs do to the drafts (the "storage"
  // event, and a timer for claims that lapse):
  //   - a draft another tab is typing in right now is shown read-only here,
  //     with its text as it grows — two tabs never write the same draft, so
  //     no keystroke of either can be lost to the other;
  //   - a draft that changed while nobody here was in it takes the new text;
  //   - one that was saved or discarded over there closes here;
  //   - one that was started over there opens here.
  // The editor this tab is typing in (focused, not held by another) is the
  // truth for its draft and is never touched.
  function syncDrafts() {
    if (!ctx || !draftsRestored) return;
    const stored = new Map(draftsFor(draftStore(), ctx.repo).map((d) => [d.key, d]));
    let redraw = false;
    for (const ed of [...editors.values()]) {
      const theirs = stored.get(ed.key);
      const held = Boolean(heldBy(theirs, tabId));
      setLocked(ed, held);
      if (!held && document.activeElement === ed.ta && !document.hidden) continue;
      if (theirs && theirs.text !== ed.ta.value) {
        ed.ta.value = ed.draft.text = theirs.text;
        ed.save.disabled = !canSave(ed);
        draftChanged();
      } else if (!theirs && isDirty(ed)) {
        // It had text and the text is gone from the store: saved or
        // discarded over there.
        editors.delete(ed.key);
        ed.el.remove();
        redraw = true;
      }
    }
    for (const [key, d] of stored) {
      if (d.kind === 'review' || editors.has(key) || d.text.trim() === '') continue;
      if (d.kind === 'edit' && !list.some((c) => c.id === d.id)) continue;
      if (d.kind !== 'edit' && (typeof d.path !== 'string' || !d.from || !d.to)) continue;
      const { owner: _owner, seen: _seen, ...draft } = d;
      setLocked(makeEditor(draft), Boolean(heldBy(d, tabId)));
      redraw = true;
    }
    if (redraw) changed();
  }
  if (typeof window !== 'undefined' && window.addEventListener) {
    window.addEventListener('storage', (ev) => {
      if (ev.key === null || ev.key === 'diffview.drafts') syncDrafts();
    });
    // Renew this tab's claim on the draft it is typing in, and notice
    // other tabs' claims lapsing (no storage event tells of that).
    setInterval(() => {
      if (editors.size === 0) return;
      // A tab in the background is not being typed in, whatever still has
      // the focus there: it lets go, so the draft can be taken up elsewhere.
      for (const ed of editors.values()) {
        if (document.activeElement === ed.ta && !ed.locked && !document.hidden) persist(ed.draft, true);
      }
      syncDrafts();
    }, 2000);
    document.addEventListener('visibilitychange', () => {
      for (const ed of editors.values()) {
        if (document.activeElement !== ed.ta) continue;
        if (document.hidden) {
          if (!ed.locked) persist(ed.draft, false);
        } else {
          // Back, with the caret still in the editor: no focus event says
          // so. Take the draft up again unless another tab has it now.
          setLocked(ed, Boolean(heldBy(storedDraft(ed.key), tabId)));
          if (!ed.locked) persist(ed.draft, true);
        }
      }
      if (!document.hidden) syncDrafts();
    });
  }

  // draftChanged tells the page (the drawer's list of unsaved drafts) that
  // a draft's text changed, once the typing pauses.
  let draftTimer = null;
  function draftChanged() {
    clearTimeout(draftTimer);
    draftTimer = setTimeout(onChange, 250);
  }

  // ---- placement ----

  const ctxKey = (c) => (c ? `${c.from}\n${c.to}\n${c.fromCommit}\n${c.newCommit}` : '');
  const PENDING = { status: 'pending', path: '', side: 'new', line: 0, endLine: 0 };

  // placementOf says where a comment or a draft shows in the selection on
  // screen: {status, path, side, line, endLine}. A saved comment's is the
  // server's answer — "pending" until it has answered for this selection.
  // A draft is placed here, against the rows that are loaded.
  function placementOf(item) {
    if (!ctx) return PENDING;
    if (isDraft(item)) {
      if (item.kind === 'edit') return PENDING;
      const host = hostFor(item.path);
      return placeDraft(item, ctx, host && host.loaded() ? host.lines(item.side) : null);
    }
    if (!item.placement || placedFor !== ctxKey(ctx)) return { ...PENDING, path: item.path, side: item.side };
    return item.placement;
  }

  // shownPath is the file a comment is drawn in: its placement's, which is
  // another path than the comment's after a rename.
  const shownPath = (item) => placementOf(item).path || item.path;

  // itemsFor lists what belongs to a file: its saved comments, then drafts
  // of new ones.
  function itemsFor(path) {
    const out = list.filter((c) => shownPath(c) === path);
    for (const ed of editors.values()) {
      if (ed.draft.kind !== 'edit' && ed.draft.path === path) out.push(ed.draft);
    }
    return out;
  }

  const isDraft = (item) => typeof item.key === 'string';

  // ---- editors ----

  function grow(ta) {
    ta.style.height = 'auto';
    ta.style.height = Math.min(400, Math.max(60, ta.scrollHeight + 2)) + 'px';
  }

  // makeEditor builds the editor for a draft. The element lives as long as
  // the draft does and is moved, not rebuilt, when the file is redrawn, so
  // the text, the caret and the undo history survive.
  function makeEditor(draft) {
    const original = draft.kind === 'edit' ? (list.find((c) => c.id === draft.id)?.body ?? '') : '';
    const ta = h('textarea', { class: 'cmt-input', rows: '3', placeholder: 'Leave a comment', 'aria-label': 'Comment', spellcheck: 'true' });
    ta.value = draft.text || '';
    const error = h('div', { class: 'cmt-error', role: 'alert', hidden: true });
    const save = h('button', { type: 'button', class: 'cmt-save primary' }, draft.kind === 'edit' ? 'Save' : 'Comment');
    const cancel = h('button', { type: 'button', class: 'cmt-cancel' }, 'Cancel');
    const where = h('span', { class: 'cmt-where' });
    const lock = h('div', { class: 'cmt-lock', hidden: true }, 'Being edited in another tab — it can be changed here when that tab leaves it.');
    const el = h('div', { class: 'cmt-card cmt-editor' },
      h('div', { class: 'cmt-head' }, where),
      lock,
      ta,
      error,
      h('div', { class: 'cmt-foot' },
        h('span', { class: 'cmt-hint' }, 'Ctrl+Enter to save · Esc to cancel'),
        cancel, save));
    const ed = { key: draft.key, draft, el, ta, where, error, save, cancel, lock, original, busy: false, locked: false };
    const sync = () => {
      draft.text = ta.value;
      save.disabled = !canSave(ed);
    };
    // What is kept of the draft: nothing for an edit with nothing changed
    // (not worth restoring), unless the claim has to be seen.
    const store = (mine) => {
      if (draft.kind === 'edit' && ta.value === original && !mine) forget(ed.key);
      else persist(draft, mine);
    };
    ta.addEventListener('focus', () => {
      // Another tab is in this very draft: look, do not type.
      setLocked(ed, Boolean(heldBy(storedDraft(ed.key), tabId)));
      if (!ed.locked) store(true);
    });
    ta.addEventListener('blur', () => {
      if (!ed.locked && editors.get(ed.key) === ed) store(false);
    });
    ta.addEventListener('input', () => {
      if (ed.locked) return;
      sync();
      grow(ta);
      store(true);
      draftChanged();
    });
    ta.addEventListener('keydown', (ev) => {
      if (ev.key === 'Enter' && (ev.ctrlKey || ev.metaKey)) {
        ev.preventDefault();
        saveEditor(ed);
      } else if (ev.key === 'Escape') {
        ev.preventDefault();
        ev.stopPropagation();
        if (!ed.locked) cancelEditor(ed);
      }
    });
    save.addEventListener('click', () => saveEditor(ed));
    cancel.addEventListener('click', () => cancelEditor(ed));
    sync();
    editors.set(ed.key, ed);
    return ed;
  }

  const isDirty = (ed) => ed.ta.value.trim() !== ed.original.trim();

  function closeEditor(ed) {
    editors.delete(ed.key);
    forget(ed.key);
    if (lastNew === ed.key) lastNew = null;
    ed.el.remove();
    changed();
  }

  async function cancelEditor(ed) {
    if (isDirty(ed) && !(await confirmDialog('Discard this comment?', 'What you have typed is not saved yet.', { confirm: 'Discard', danger: true }))) {
      if (ed.el.isConnected) ed.ta.focus();
      return;
    }
    if (editors.get(ed.key) === ed) closeEditor(ed);
  }

  async function saveEditor(ed) {
    const body = ed.ta.value;
    if (!canSave(ed)) return;
    ed.busy = true;
    ed.save.disabled = true;
    ed.error.hidden = true;
    try {
      if (ed.draft.kind === 'edit') {
        const saved = await api.editComment(ed.draft.id, body);
        // Only the text changed: it is where it was.
        list = list.map((c) => (c.id === saved.id ? { ...saved, placement: c.placement } : c));
      } else {
        const { key: _key, text: _text, ts: _ts, ...anchor } = ed.draft;
        // A draft that outlived a rewrite of its change (it was found again
        // by its quote) is saved against the content it is shown on now.
        const p = placementOf(ed.draft);
        if (p.status === 'moved') {
          Object.assign(anchor, { commit: sideCommit(ctx, anchor.side), line: p.line, endLine: p.endLine, from: ctx.from, to: ctx.to, changes: ctx.changes });
        }
        const saved = await api.addComment({ ...anchor, body });
        // Made on what is on screen, so that is where it is; the server's
        // own answer follows with the next fetch.
        saved.placement = { status: 'exact', path: saved.path, side: saved.side, line: saved.line, endLine: saved.endLine };
        list = [...list.filter((c) => c.id !== saved.id), saved];
      }
      const id = ed.draft.kind === 'edit' ? ed.draft.id : list[list.length - 1].id;
      closeEditor(ed);
      // The card replaces the editor; make sure it is not left behind the
      // sticky header or below the fold.
      showCard(id);
    } catch (err) {
      ed.busy = false;
      ed.save.disabled = !canSave(ed);
      ed.error.textContent = `Could not save: ${err.message}`;
      ed.error.hidden = false;
      if (err.status === 404 && ed.draft.kind === 'edit') reload(); // deleted in another tab
    }
  }

  // ensureVisible scrolls the pane just enough to show el whole: clear of
  // the file header stuck to the top of the pane (which scrollIntoView
  // knows nothing about) and of the pane's bottom edge.
  function ensureVisible(el) {
    const pane = el.closest('#main');
    const section = el.closest('section.file');
    if (!pane || !section) return;
    const header = section.querySelector('.file-header');
    const view = pane.getBoundingClientRect();
    const top = view.top + (header ? header.offsetHeight : 0) + 8;
    const bottom = view.bottom - 8;
    const box = el.getBoundingClientRect();
    if (box.top < top) pane.scrollTop -= top - box.top;
    else if (box.bottom > bottom) pane.scrollTop += Math.min(box.bottom - bottom, box.top - top);
  }

  function focusEditor(ed) {
    if (!ed.el.isConnected) return;
    grow(ed.ta);
    ed.ta.focus({ preventScroll: true });
    ensureVisible(ed.el);
  }

  // showCard brings a saved comment's card into view; flash draws the eye.
  function showCard(id, flash = false) {
    const el = document.querySelector(`.cmt-card[data-id="${id}"]`);
    if (!el) return false;
    ensureVisible(el);
    if (flash) {
      el.classList.add('cmt-flash');
      setTimeout(() => el.classList.remove('cmt-flash'), 1600);
    }
    return true;
  }

  // openDraft opens (or returns to) the editor for a draft.
  function openDraft(draft) {
    draft.key = draftKey(draft);
    let ed = editors.get(draft.key);
    if (!ed) {
      ed = makeEditor(draft);
      changed();
    }
    focusEditor(ed);
    return ed;
  }

  const hostFor = (path) => [...hosts].find((host) => host.path === path && host.el.isConnected) || null;

  // startLine opens an editor for lines line..endLine of a side of a host.
  function startLine(host, side, line, endLine = line) {
    if (!ctx || !host.loaded() || frozen()) return null;
    if (side === 'old' && !host.plain) {
      // Unchanged lines are in the new file too, and that is the file the
      // author will edit: a comment that touches no deleted line belongs
      // to the new side, whichever number was clicked.
      let all = true;
      for (let n = line; n <= endLine && all; n++) all = host.toNew(n) > 0;
      if (all) [side, line, endLine] = ['new', host.toNew(line), host.toNew(endLine)];
    }
    const quote = makeQuote(host.lines(side), line, endLine);
    if (quote.length === 0) return null;
    host.reveal();
    const ed = openDraft({
      kind: 'line', from: ctx.from, to: ctx.to, changes: ctx.changes, commit: sideCommit(ctx, side),
      path: host.path, side, line, endLine, sig: host.sig || '', quote, text: '',
    });
    lastNew = ed.key;
    return ed;
  }

  function startFile(host) {
    if (!ctx || frozen()) return;
    host.reveal();
    openDraft({
      kind: 'file', from: ctx.from, to: ctx.to, changes: ctx.changes, commit: ctx.newCommit,
      path: host.path, side: 'new', line: 0, endLine: 0, sig: host.sig || '', quote: [], text: '',
    });
  }

  function startEdit(comment) {
    openDraft({ kind: 'edit', id: comment.id, path: comment.path, text: comment.body });
  }

  // extendTo grows the newest line draft to take in another line of the
  // same file and side (shift-click). False if there is nothing to grow.
  function extendTo(host, side, line) {
    const ed = lastNew && editors.get(lastNew);
    if (!ed || ed.draft.kind !== 'line' || ed.draft.path !== host.path) return false;
    // Only a draft that is on screen, on the very content shown: one made
    // in another selection, or on a commit since rewritten, counts lines of
    // another text, and its numbers must not be mixed with these.
    if (!ed.el.isConnected || !host.el.contains(ed.el)) return false;
    if (ed.draft.from !== ctx.from || ed.draft.to !== ctx.to || ed.draft.commit !== sideCommit(ctx, ed.draft.side)) return false;
    if (side === 'old' && ed.draft.side === 'new' && host.toNew(line)) [side, line] = ['new', host.toNew(line)];
    if (ed.draft.side !== side) return false;
    const start = Math.min(ed.draft.line, line);
    const end = Math.max(ed.draft.endLine, line);
    editors.delete(ed.key);
    forget(ed.key);
    Object.assign(ed.draft, { line: start, endLine: end, quote: makeQuote(host.lines(side), start, end) });
    ed.draft.key = ed.key = lastNew = draftKey(ed.draft);
    editors.set(ed.key, ed);
    persist(ed.draft);
    changed();
    focusEditor(ed);
    return true;
  }

  // remove deletes a comment at once — no question asked — and offers to
  // undo it for a few seconds. Undo posts it again: same anchor and text,
  // a new id.
  async function remove(comment) {
    try {
      await api.deleteComment(comment.id);
    } catch (err) {
      if (err.status !== 404) {
        alertDialog('Could not delete the comment', err.message);
        return;
      }
    }
    list = list.filter((c) => c.id !== comment.id);
    const ed = editors.get(`edit:${comment.id}`);
    if (ed) closeEditor(ed);
    else changed();
    const { id: _id, created: _created, updated: _updated, placement, ...again } = comment;
    toast('Comment deleted', {
      action: 'Undo',
      ms: 6000,
      onAction: async () => {
        try {
          // The server keeps a deleted comment for a moment: it comes
          // back as it was, id and all. Past that, it is posted anew.
          let saved;
          try {
            saved = await api.restoreComment(comment.id);
          } catch (err) {
            if (err.status !== 404) throw err;
            saved = await api.addComment(again);
          }
          saved.placement = placement;
          list = [...list.filter((c) => c.id !== saved.id), saved];
          changed();
          showCard(saved.id, true);
        } catch (err) {
          alertDialog('Could not restore the comment', err.message);
        }
      },
    });
  }

  // ---- drawing ----

  function card(item, placement) {
    if (isDraft(item)) {
      const ed = editors.get(item.key);
      ed.where.textContent = item.kind === 'file' ? 'Comment on this file' : `Comment on line${item.endLine > item.line ? 's' : ''} ${lineLabel(item, placement)}`;
      return ed.el;
    }
    const editing = editors.get(`edit:${item.id}`);
    if (editing) {
      editing.where.textContent = item.kind === 'file' ? 'Editing the comment on this file' : `Editing the comment on ${lineLabel(item, placement)}`;
      editing.el.dataset.id = item.id;
      return editing.el;
    }
    const edit = h('button', { type: 'button', class: 'cmt-edit' }, 'Edit');
    const del = h('button', { type: 'button', class: 'cmt-del' }, 'Delete');
    edit.addEventListener('click', () => startEdit(item));
    del.addEventListener('click', () => remove(item));
    const outdated = placement.status === 'outdated';
    const tags = [];
    if (placement.status === 'moved') {
      const was = placement.path !== item.path ? `${item.path}:${lineLabel(item)}` : `line ${lineLabel(item)}`;
      tags.push(h('span', { class: 'tag cmt-tag', title: 'The change was rewritten since this comment was made; its lines are unchanged and were followed here' }, `moved from ${was}`));
    }
    if (outdated) {
      // Said in words, on the card: why it is no longer on a line.
      tags.push(h('span', { class: 'tag warn cmt-tag', title: 'The code this comment was made on is no longer there as it was; it is shown with the code as it was' },
        placement.reason ? `outdated: ${placement.reason.replace(/^the lines are /, '')}` : 'outdated'));
    }
    let label = 'Whole file';
    if (item.kind !== 'file') label = outdated ? `Was on line ${lineLabel(item)}` : `Line ${lineLabel(item, placement)}`;
    return h('div', { class: 'cmt-card' + (outdated ? ' cmt-outdated' : ''), dataset: { id: item.id } },
      h('div', { class: 'cmt-head' },
        h('span', { class: 'cmt-where' }, label),
        tags,
        h('span', { class: 'cmt-age', title: item.updated }, relativeAge(item.updated)),
        h('span', { class: 'cmt-spacer' }),
        frozen() ? null : [edit, del]),
      outdated && item.quote.length ? h('pre', { class: 'cmt-quote' }, item.quote.join('\n')) : null,
      h('div', { class: 'cmt-text' }, item.body));
  }

  // stackAfter returns the box under a row that comment cards go into,
  // making the row that holds it on first use.
  function stackAfter(host, made, tr, side) {
    let row = made.get(tr);
    if (!row) {
      const cell = (cls, span) => h('td', { class: 'cmt-cell' + cls, colspan: String(span) }, h('div', { class: 'cmt-stack' }));
      row = host.split()
        ? h('tr', { class: 'cmt-row' }, cell(' old', 2), cell(' new', 2))
        : h('tr', { class: 'cmt-row' }, cell('', host.plain ? 2 : 3));
      tr.after(row);
      made.set(tr, row);
    }
    const cells = row.children;
    return (host.split() && side === 'new' ? cells[1] : cells[0]).firstElementChild;
  }

  // holdFocus notes the editor the reader is typing in, if it is in this
  // host: redrawing moves the editor's element, which drops the focus.
  function holdFocus(host) {
    const active = document.activeElement;
    if (!active || !active.classList || !active.classList.contains('cmt-input') || !host.el.contains(active)) return null;
    return { el: active, caret: [active.selectionStart, active.selectionEnd] };
  }

  function decorate(host) {
    if (!ctx) return;
    const body = host.body;
    // A redraw must not cost the reader the caret.
    const held = host.held || holdFocus(host);
    host.held = null;
    const focused = held ? held.el : null;
    const caret = held ? held.caret : null;

    for (const tr of [...body.querySelectorAll('tr.cmt-row')]) tr.remove();
    for (const cls of ['cmt-range', 'cmt-mark']) {
      for (const td of [...body.querySelectorAll('td.' + cls)]) td.classList.remove(cls);
    }
    if (host.box) host.box.remove();
    const box = h('div', { class: 'cmt-filebox' });
    host.box = box;

    const made = new Map();
    let count = 0;
    for (const item of itemsFor(host.path)) {
      const p = placementOf(item);
      if (p.status === 'elsewhere') continue;
      if (host.plain && item.side === 'old') continue;
      if (!isDraft(item)) count++;
      if (item.kind === 'file' || p.status === 'outdated') {
        // An unsaved draft whose lines cannot be found is not shown here:
        // the review panel lists it, with its text.
        if (!(isDraft(item) && p.status === 'outdated')) box.append(card(item, p));
        continue;
      }
      // (drawn: a host may have its rows loaded but, for now, no table.)
      if (p.status === 'pending' || !host.loaded() || (host.drawn && !host.drawn())) continue;
      const tr = host.trFor(item.side, p.endLine);
      if (!tr) {
        // No such line in what is shown (a draft restored onto a file that
        // has since changed under the same commit cannot happen; a file
        // collapsed to a note can): keep it reachable at the top.
        box.append(card(item, p));
        continue;
      }
      stackAfter(host, made, tr, item.side).append(card(item, p));
      for (let n = p.line; n <= p.endLine; n++) {
        const row = n === p.endLine ? tr : host.trFor(item.side, n);
        if (!row) continue;
        row.querySelector(`td.ln.${item.side}`)?.classList.add('cmt-range');
        row.querySelector(`td.code.${item.side}`)?.classList.add('cmt-range');
      }
      tr.querySelector(`td.ln.${item.side}`)?.classList.add('cmt-mark');
    }
    if (box.childNodes.length) body.prepend(box);
    setCount(host, count);
    for (const ed of editors.values()) if (host.el.contains(ed.el)) grow(ed.ta);
    if (focused && focused.isConnected && document.activeElement !== focused) {
      focused.focus({ preventScroll: true });
      focused.setSelectionRange(caret[0], caret[1]);
    }
  }

  function setCount(host, n) {
    host.countEl.textContent = n ? String(n) : '';
    host.countEl.hidden = n === 0;
    host.countEl.title = `${n} comment${n === 1 ? '' : 's'} on this file`;
  }

  // required lists the line ranges of a host's file that carry a comment
  // or an editor, so the file view can keep them out of collapsed runs.
  function required(host) {
    const out = [];
    for (const item of itemsFor(host.path)) {
      if (item.kind === 'file') continue;
      const p = placementOf(item);
      if (p.status === 'exact' || p.status === 'moved') out.push({ side: item.side, line: p.line, endLine: p.endLine });
    }
    return out;
  }

  function refreshAll() {
    for (const host of [...hosts]) {
      if (!host.el.isConnected) hosts.delete(host);
      else host.refresh();
    }
  }

  function changed() {
    refreshAll();
    onChange();
  }

  // ---- the gutter ----

  // lineAt names the line a pointer event is on: {side, line, gutter}.
  function lineAt(host, target) {
    const td = target && target.closest ? target.closest('td') : null;
    const tr = td ? td.closest('tr.row') : null;
    if (!tr || !host.el.contains(tr)) return null;
    let side = 'new';
    if (host.split()) side = td.classList.contains('old') ? 'old' : 'new';
    else if (!host.plain) side = tr.querySelector('td.code')?.dataset.side || 'new';
    const line = Number(tr.querySelector(`td.ln.${side}`)?.dataset.line);
    return line ? { side, line, gutter: td.classList.contains('ln') } : null;
  }

  function paintDrag() {
    for (const td of [...drag.host.el.querySelectorAll('td.cmt-sel')]) td.classList.remove('cmt-sel');
    for (let n = Math.min(drag.from, drag.to); n <= Math.max(drag.from, drag.to); n++) {
      drag.host.trFor(drag.side, n)?.querySelector(`td.ln.${drag.side}`)?.classList.add('cmt-sel');
    }
  }

  function endDrag(commit) {
    const d = drag;
    drag = null;
    if (!d) return;
    document.body.classList.remove('cmt-dragging');
    for (const td of [...d.host.el.querySelectorAll('td.cmt-sel')]) td.classList.remove('cmt-sel');
    if (commit) startLine(d.host, d.side, Math.min(d.from, d.to), Math.max(d.from, d.to));
  }

  function wireGutter(host) {
    host.el.addEventListener('pointerdown', (ev) => {
      if (ev.button !== 0 || frozen()) return;
      const at = lineAt(host, ev.target);
      if (!at || !at.gutter) return;
      ev.preventDefault(); // no text selection while dragging down the numbers
      if (ev.shiftKey && extendTo(host, at.side, at.line)) return;
      drag = { host, side: at.side, from: at.line, to: at.line };
      document.body.classList.add('cmt-dragging');
      paintDrag();
      window.addEventListener('pointerup', () => endDrag(true), { once: true });
      window.addEventListener('pointercancel', () => endDrag(false), { once: true });
    });
    host.el.addEventListener('pointerover', (ev) => {
      const at = lineAt(host, ev.target);
      hover = at ? { host, side: at.side, line: at.line } : null;
      // A range stays on the side it started on; rows of the other side
      // that the pointer crosses are simply not part of it.
      if (drag && drag.host === host && at && at.side === drag.side && at.line !== drag.to) {
        drag.to = at.line;
        paintDrag();
      }
    });
    host.el.addEventListener('pointerleave', () => {
      if (hover && hover.host === host) hover = null;
    });
  }

  function attach(host) {
    const button = h('button', { type: 'button', class: 'cmt-file-btn', title: 'Comment on this file as a whole', 'aria-label': `Comment on ${host.path}` },
      h('span', { class: 'icon', 'aria-hidden': 'true' }, '✎'), h('span', { class: 'label' }, 'Comment'));
    button.addEventListener('click', () => startFile(host));
    host.countEl = h('span', { class: 'cmt-count', hidden: true });
    host.box = null;
    hosts.add(host);
    wireGutter(host);
    // The cards are as wide as the file body, not as an unwrapped table.
    if (typeof ResizeObserver !== 'undefined') {
      new ResizeObserver(() => {
        if (host.body.clientWidth) host.el.style.setProperty('--cmt-max', host.body.clientWidth + 'px');
      }).observe(host.body);
    }
    return {
      button,
      count: host.countEl,
      required: () => (ctx ? required(host) : []),
      // hold: the host is about to rebuild its body (decorate follows).
      hold: () => {
        host.held = holdFocus(host);
      },
      decorate: () => decorate(host),
    };
  }

  // ---- the server's copy ----

  // reload fetches the review, with every comment placed in the selection
  // on screen. Fetches can overlap (a save here, an event from another
  // tab, a new selection): only the newest one's answer is used, or an
  // older answer arriving late would bring back a deleted comment.
  function reload() {
    const mine = ++seq;
    const forCtx = ctx;
    const selection = forCtx ? { from: forCtx.from, to: forCtx.to, fromCommit: forCtx.fromCommit, toCommit: forCtx.newCommit } : {};
    settled = api.comments(selection).then(
      (data) => {
        if (mine !== seq) return;
        list = data.comments;
        placedFor = forCtx ? ctxKey(forCtx) : null;
        const body = overallDirty ? review.body : data.review.body;
        review = { ...data.review, body, finished: review.finished || data.review.finished };
        loaded = true;
        restoreDrafts();
        changed();
      },
      (err) => {
        // Nothing is concluded from a failure: what is shown stays, and
        // the next event, selection or Reload asks again.
        if (mine === seq) console.warn('could not load comments:', err.message);
      },
    );
    return settled;
  }

  // setOverall changes the overall comment; it is saved shortly after the
  // typing stops (flushOverall saves at once).
  function setOverall(body) {
    review = { ...review, body };
    overallDirty = true;
    persist({ kind: 'review', key: 'review', text: body });
    clearTimeout(overallTimer);
    overallTimer = setTimeout(flushOverall, OVERALL_SAVE_MS);
  }

  async function flushOverall() {
    clearTimeout(overallTimer);
    overallTimer = null;
    if (!overallDirty) return true;
    const body = review.body;
    try {
      await api.setReview(body);
      if (review.body === body) {
        overallDirty = false;
        forget('review');
      }
      onChange();
      return true;
    } catch (err) {
      console.warn('could not save the overall comment:', err.message);
      onChange();
      return false;
    }
  }

  return {
    attach,
    reload,
    // setContext names the selection now on screen (an /api/diff response
    // and its refs). Called before the file views for it are created.
    setContext(diff, sel) {
      const before = ctxKey(ctx);
      ctx = { ...selectionContext(diff, sel), files: new Map(diff.files.map((f) => [f.path, f])) };
      restoreDrafts();
      // Placements are per selection (and per commit shown): ask again.
      // Until the answer is in, saved comments are "pending" and not drawn.
      if (ctxKey(ctx) !== before || placedFor !== ctxKey(ctx)) reload();
    },
    // settled resolves when the fetch now in flight has been applied.
    settled: () => settled,
    // find returns the saved comment with this id, as it is now.
    find: (id) => list.find((c) => c.id === id) || null,
    get context() {
      return ctx;
    },
    get comments() {
      return list;
    },
    get review() {
      return review;
    },
    get overallSaved() {
      return !overallDirty;
    },
    setOverall,
    flushOverall,
    placementOf,
    // entries pairs every saved comment with where it shows now.
    entries: () => list.map((comment) => ({ comment, placement: placementOf(comment) })),
    // drafts lists the open editors' drafts with text in them.
    drafts: () => [...editors.values()].filter(isDirty).map((ed) => ed.draft),
    // countFor is the number of comments showing on a file in this selection.
    countFor(path) {
      if (!ctx) return 0;
      return list.filter((c) => {
        const p = placementOf(c);
        return (p.path || c.path) === path && p.status !== 'elsewhere' && p.status !== 'pending';
      }).length;
    },
    // commentAtPointer starts a comment on the line under the pointer.
    commentAtPointer() {
      if (!hover || !hover.host.el.isConnected) return false;
      return Boolean(startLine(hover.host, hover.side, hover.line));
    },
    // commentAt starts a comment on a line of a file that is on screen.
    commentAt(path, side, line) {
      const host = hostFor(path);
      return Boolean(host && startLine(host, side, line));
    },
    // flash draws the eye to a comment's card (after a jump).
    flash: (id) => showCard(id, true),
    // showDraft brings an open editor into view. False if it is not drawn
    // in this selection.
    showDraft(key) {
      const ed = editors.get(key);
      if (!ed || !ed.el.isConnected) return false;
      hostFor(ed.draft.path)?.reveal();
      focusEditor(ed);
      return true;
    },
    discardDraft(key) {
      const ed = editors.get(key);
      if (ed) closeEditor(ed);
    },
    // discardDrafts closes every editor, typed text and all (Discard all).
    discardDrafts() {
      for (const ed of [...editors.values()]) {
        editors.delete(ed.key);
        forget(ed.key);
        ed.el.remove();
      }
      lastNew = null;
      changed();
    },
    // markFinished: the review was handed over (here or in another tab).
    // setGone: the server stopped answering. Nothing can be saved, so
    // nothing offers to: cards lose Edit/Delete, editors keep their text
    // but their Save is off. (Coming back is a page reload.)
    setGone(now) {
      if (gone === Boolean(now)) return;
      gone = Boolean(now);
      for (const ed of editors.values()) ed.save.disabled = !canSave(ed);
      changed();
    },
    get gone() {
      return gone;
    },
    markFinished() {
      if (review.finished) return;
      review = { ...review, finished: true };
      for (const ed of editors.values()) ed.save.disabled = !canSave(ed);
      changed();
    },
    // check asks the server how the review stands — when the tab comes
    // back to the front, where no event may have reached it. A server that
    // is gone answers through api.js's serverEvents.
    check() {
      api.review().then((r) => r.finished && this.markFinished(), () => {});
    },
  };
}
