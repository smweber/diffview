// The stacked diff: the file views of one selection inside the scrolling
// main pane, plus everything that needs to know where the reader is —
// current file, position capture/restore, file and hunk stepping.
import { h } from './dom.js';
import { createFileView } from './fileview.js';

const HUNK_OFFSET = 60; // px of context kept above a hunk that n/p jumps to
const USER_SCROLL_MS = 1500; // how long after input a scroll counts as the reader's
// Memory: how many table rows may stay in the DOM before the tables of
// files far from the viewport are let go (fileview.js release), how far
// "far" at least is, and how long the pane must rest before it is done.
// A drawn row is the costly part of a loaded file — some dozens of nodes
// with their style and layout — so a diff below the limit never releases
// anything.
const MAX_DRAWN_ROWS = 20000;
const KEEP_PX = 3000; // more than the margin files are loaded and restored at
const SWEEP_MS = 1000;
const SCROLL_KEYS = new Set(['ArrowUp', 'ArrowDown', 'PageUp', 'PageDown', 'Home', 'End', ' ']);

// createDiffPane manages #files inside #main.
//   getView()               "unified" | "split"
//   fetchRows(info)         resolves to /api/diff/file for that file
//   viewedState(info)       "viewed" | "changed" (viewed, but the diff has
//                           changed since) | "none"
//   onViewed(view, checked) the reader ticked a file's Viewed box
//   onStale()               a file's rows turned out not to match the list
//   onCurrent(view)         the current file changed (null: none)
//   onScroll()              the pane scrolled (at most once per frame)
//   comments                the comments controller, handed to every file view
export function createDiffPane({ getView, fetchRows, viewedState, onViewed, onStale, onCurrent, onScroll, comments = null }) {
  const mainEl = document.getElementById('main');
  const filesEl = document.getElementById('files');
  let views = [];
  let byPath = new Map();
  let observer = null;
  let focused = null; // the hunk n/p last jumped to: {top, rows}
  let stuckAt = null; // scrollTop at which that hunk could not be placed
  let hunkSeq = 0;
  let sweepTimer = null;
  let keepAll = false; // the browser's find was asked for: release nothing more

  // The current file is a piece of state, not something read off the scroll
  // position each time: in a diff too short to scroll, or at the end of a
  // long one, the file the reader just went to cannot reach the top of the
  // pane. j/k, n/p, the tree, the finder and the URL set it. Scrolling —
  // any scrolling: wheel, keys, scrollbar, or a script — moves it to the
  // file under the header (track), with one exception: a file that was
  // gone to but sits below the header because the pane is scrolled to the
  // bottom stays current, unless the reader's own input moved the pane.
  // (The browser's adjustment for content loading above keeps the same
  // file under the header, so it changes nothing.)
  let currentView = null;
  let lastInput = 0;
  let dragging = false;

  function setCurrent(view) {
    if (view === currentView) return;
    if (currentView) currentView.el.classList.remove('current');
    currentView = view || null;
    if (currentView) currentView.el.classList.add('current');
    // The current file is never without its table (sweep leaves it alone).
    if (currentView) currentView.revive();
    onCurrent(currentView);
  }

  // choose is setCurrent for a deliberate move: whatever scrolling follows
  // is ours, even if the reader's hand was on the wheel a moment ago.
  function choose(view) {
    lastInput = 0;
    setCurrent(view);
  }

  const noteInput = () => {
    lastInput = Date.now();
  };
  mainEl.addEventListener('wheel', noteInput, { passive: true });
  mainEl.addEventListener('touchstart', noteInput, { passive: true });
  mainEl.addEventListener('touchmove', noteInput, { passive: true });
  // Dragging the scrollbar: pointer down on the pane itself.
  mainEl.addEventListener('pointerdown', (ev) => {
    if (ev.target === mainEl) dragging = true;
    noteInput();
  });
  window.addEventListener('pointerup', () => {
    dragging = false;
  });
  document.addEventListener('keydown', (ev) => {
    if (SCROLL_KEYS.has(ev.key)) noteInput();
  });

  // track makes the current file follow the scroll position (see above).
  // Run once per frame while scrolling, and on demand before the position
  // is written down (a history entry about to be left).
  function track() {
    if (filesEl.hidden || views.length === 0) return;
    const under = views[scrollIndex()] || null;
    if (under === currentView) return;
    const byReader = dragging || Date.now() - lastInput < USER_SCROLL_MS;
    if (byReader) lastInput = Date.now(); // momentum keeps it the reader's scroll
    const atBottom = mainEl.scrollTop + mainEl.clientHeight >= mainEl.scrollHeight - 1;
    const parkedBelow = currentView && currentView.el.getBoundingClientRect().top > paneTop() + 1 && atBottom;
    if (byReader || !parkedBelow) setCurrent(under);
  }

  let framePending = false;
  mainEl.addEventListener('scroll', () => {
    if (framePending) return;
    framePending = true;
    requestAnimationFrame(() => {
      framePending = false;
      track();
      onScroll();
    });
    // Not per frame: one timer, pushed back while the pane keeps moving.
    clearTimeout(sweepTimer);
    sweepTimer = setTimeout(sweep, SWEEP_MS);
  }, { passive: true });

  // sweep releases the tables of the files furthest from the viewport once
  // more rows are drawn than MAX_DRAWN_ROWS, until no more than that are.
  // Only while the pane rests, and never the current file or one within
  // KEEP_PX of the viewport; a file comes back when it nears the viewport
  // again (the observer in show) or anything asks for its rows (load).
  function sweep() {
    sweepTimer = null;
    if (keepAll || filesEl.hidden) return;
    let total = 0;
    for (const v of views) total += v.drawn();
    if (total <= MAX_DRAWN_ROWS) return;
    const pane = mainEl.getBoundingClientRect();
    const far = [];
    for (const v of views) {
      if (v === currentView || v.drawn() === 0) continue;
      const box = v.el.getBoundingClientRect();
      const dist = Math.max(pane.top - box.bottom, box.top - pane.bottom);
      if (dist > KEEP_PX) far.push({ v, dist });
    }
    far.sort((a, b) => b.dist - a.dist);
    for (const { v } of far) {
      if (total <= MAX_DRAWN_ROWS) break;
      total -= v.release();
    }
  }

  // The browser's find-in-page only finds what is in the DOM, so asking
  // for it (the keys; the menu cannot be seen from here) brings every
  // released table back, and nothing is released again in this diff.
  document.addEventListener('keydown', (ev) => {
    const find = ((ev.ctrlKey || ev.metaKey) && (ev.key === 'f' || ev.key === 'F' || ev.key === 'g' || ev.key === 'G')) || ev.key === 'F3';
    if (!find || keepAll) return;
    keepAll = true;
    for (const v of views) v.revive();
  });

  const paneTop = () => mainEl.getBoundingClientRect().top;

  // show replaces the pane's content with the files of `diff`. With
  // keepState, files that are still there keep their collapsed state and —
  // if their diff is unchanged — their expansions.
  function show(diff, { keepState = false } = {}) {
    const saved = keepState ? new Map(views.map((v) => [v.info.path, v.getState()])) : null;
    if (observer) observer.disconnect();
    // Load a file's rows shortly before it scrolls into view — once (a
    // failed load is retried by its button, not by scrolling past again).
    // Files stay observed: one whose table was released (sweep) is drawn
    // again each time it comes near.
    const asked = new Set();
    observer = new IntersectionObserver(
      (entries) => {
        for (const entry of entries) {
          if (!entry.isIntersecting) continue;
          const v = views.find((x) => x.el === entry.target);
          if (!v) continue;
          if (asked.has(v)) v.revive();
          else v.load();
          asked.add(v);
        }
      },
      { root: mainEl, rootMargin: '1000px 0px' },
    );
    focused = null;
    keepAll = false;
    setCurrent(null);
    views = diff.files.map((info) => {
      const mark = viewedState(info);
      const view = createFileView(info, {
        fetchRows: () => fetchRows(info),
        getView,
        viewed: mark === 'viewed',
        changedSinceViewed: mark === 'changed',
        onViewed: (checked) => onViewed(view, checked),
        onStale,
        restore: (saved && saved.get(info.path)) || null,
        comments,
      });
      return view;
    });
    byPath = new Map(views.map((v) => [v.info.path, v]));
    if (views.length === 0) {
      filesEl.replaceChildren(h('div', { class: 'message' }, 'No changes in this selection.'));
      return;
    }
    filesEl.replaceChildren(...views.map((v) => v.el));
    for (const v of views) observer.observe(v.el);
    setCurrent(views[0]);
  }

  function showMessage(text, isError = false) {
    if (observer) observer.disconnect();
    setCurrent(null);
    views = [];
    byPath = new Map();
    filesEl.replaceChildren(h('div', { class: 'message' + (isError ? ' error' : '') }, text));
  }

  // scrollIndex is the file under the sticky-header position: the last one
  // whose top has reached the top of the pane (the first, before any has).
  function scrollIndex() {
    const top = paneTop() + 1;
    let lo = 0;
    let hi = views.length;
    while (lo < hi) {
      const mid = (lo + hi) >> 1;
      if (views[mid].el.getBoundingClientRect().top <= top) lo = mid + 1;
      else hi = mid;
    }
    return Math.max(0, lo - 1);
  }

  const current = () => (filesEl.hidden ? null : currentView);
  const isStuck = (view) => view.el.getBoundingClientRect().top <= paneTop() + 1;

  // position describes where the reader is, for the URL and for reloads:
  // {path, row, side, line, offset} (the last four absent when no row of
  // the current file is under its header), or null at the very top. It is
  // measured now, from the live scroll position (track first: the last
  // scroll event's frame may not have run yet).
  function position() {
    track();
    const view = current();
    if (!view) return null;
    const under = views[scrollIndex()];
    if (view !== under) return { path: view.info.path }; // could not be scrolled to the top
    if (mainEl.scrollTop <= 0) return view === views[0] ? null : { path: view.info.path };
    return { path: view.info.path, ...((isStuck(view) && view.anchor()) || {}) };
  }

  // goTo makes a file current and scrolls to it, and to a line in it when
  // given, loading the file first. False if the file is not in this diff.
  async function goTo({ path, side = 'new', line = null, offset = 0 }) {
    const view = byPath.get(path);
    if (!view) return false;
    choose(view);
    view.el.scrollIntoView({ block: 'start' });
    if (line) {
      await view.load();
      if (byPath.get(path) !== view) return false; // replaced meanwhile
      view.scrollToLine(side, line, offset);
    }
    return true;
  }

  // goTop returns to the start: first file current, scrolled to the top.
  function goTop() {
    choose(views[0] || null);
    mainEl.scrollTop = 0;
  }

  // rerender redraws every loaded file after change() altered how they lay
  // out (unified/split, wrapping) and puts the row the reader was on back
  // where it was. The row is measured before anything changes: measuring
  // the old table under the new styles lands on a neighbouring row.
  function rerender(change) {
    const view = views[scrollIndex()];
    const stuck = Boolean(view) && !filesEl.hidden && isStuck(view);
    const at = stuck ? view.anchor() : null;
    change();
    for (const v of views) v.render();
    focused = null;
    if (at) view.placeRow(at.row, at.offset, at.into);
    else if (stuck) view.el.scrollIntoView({ block: 'start' });
  }

  // stepFile moves to the next (dir > 0) or previous file. Going back from
  // the middle of a file first returns to that file's start.
  function stepFile(dir) {
    if (views.length === 0 || filesEl.hidden) return;
    const i = Math.max(0, views.indexOf(currentView));
    let target = views[i + 1];
    if (dir < 0) {
      const inside = views[i].el.getBoundingClientRect().top < paneTop() - 1;
      target = inside ? views[i] : views[i - 1];
    }
    if (!target) return;
    choose(target);
    target.el.scrollIntoView({ block: 'start' });
  }

  function focus(hunk) {
    if (focused) for (const row of focused.rows) row.classList.remove('hunk-focus');
    focused = hunk;
    if (hunk) for (const row of hunk.rows) row.classList.add('hunk-focus');
  }

  // stepHunk moves to the next or previous change block, across files,
  // loading files on the way and skipping collapsed ones.
  async function stepHunk(dir) {
    if (views.length === 0 || filesEl.hidden) return;
    const mine = ++hunkSeq;
    for (let i = Math.max(0, views.indexOf(currentView)); i >= 0 && i < views.length; i += dir) {
      const view = views[i];
      if (view.isCollapsed()) continue;
      await view.load();
      if (mine !== hunkSeq || views[i] !== view) return;
      const want = paneTop() + view.header.offsetHeight + HUNK_OFFSET;
      const hunks = view.hunks();
      const tops = hunks.map((hk) => hk.top.getBoundingClientRect().top);
      let k = -1;
      if (focused && view === currentView && hunks.some((hk) => hk.top === focused.top)) {
        // Step from the hunk the reader is on, wherever it sits on screen:
        // at the end of the page (or in a diff too short to scroll) a hunk
        // cannot be brought up to the line, and looking for "the first one
        // below the line" would find the same hunk for ever.
        const at = hunks.findIndex((hk) => hk.top === focused.top);
        // ... unless the reader has scrolled away from it since.
        const moved = stuckAt === null ? Math.abs(tops[at] - want) > 2 : stuckAt !== mainEl.scrollTop;
        if (!moved) k = at + dir >= 0 && at + dir < hunks.length ? at + dir : -2;
      }
      if (k === -1) {
        // At the very top nothing has been stepped to yet, and the first
        // hunk may already sit above the line: it is still the next one.
        if (dir > 0 && !focused && mainEl.scrollTop <= 0 && hunks.length) k = 0;
        else if (dir > 0) k = tops.findIndex((t) => t > want + 1);
        else for (let j = tops.length - 1; j >= 0 && k < 0; j--) if (tops[j] < want - 1) k = j;
        // Another file than the current one: every hunk is a candidate.
        if (k < 0 && view !== currentView && hunks.length) k = dir > 0 ? 0 : hunks.length - 1;
      }
      if (k < 0) continue;
      choose(view);
      mainEl.scrollTop += tops[k] - want;
      focus(hunks[k]);
      stuckAt = Math.abs(hunks[k].top.getBoundingClientRect().top - want) > 2 ? mainEl.scrollTop : null;
      return;
    }
  }

  // focusedLine names the last line of the change block n/p last jumped
  // to — where `c` comments when the pointer is on no line: {path, side,
  // line}, or null. With `first` it is the block's first line (what the
  // URL names after n/p).
  function focusedLine({ first = false } = {}) {
    if (!focused || !currentView || filesEl.hidden) return null;
    const tr = focused.rows[first ? 0 : focused.rows.length - 1];
    if (!tr || !tr.isConnected) return null;
    const cells = tr.querySelectorAll('td.code[data-row]');
    const cell = cells[cells.length - 1]; // the new side when the row has both
    if (!cell) return null;
    const side = cell.dataset.side;
    const line = Number(tr.querySelector(`td.ln.${side}`)?.dataset.line);
    return line ? { path: currentView.info.path, side, line } : null;
  }

  return {
    show,
    showMessage,
    focusedLine,
    current,
    position,
    goTo,
    goTop,
    rerender,
    stepFile,
    stepHunk,
    get views() {
      return views;
    },
    view: (path) => byPath.get(path) || null,
  };
}
