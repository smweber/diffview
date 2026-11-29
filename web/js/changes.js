// The Changes panel: the jj log as a list, with a revset box above it.
// Picking is reported to the caller; this module only draws.
import { api } from './api.js';
import { h } from './dom.js';
import { foldRow, immutableDepth } from './fold.js';
import { changeRef, firstLine, relativeAge, shortChangeId } from './format.js';
import { layoutGraph, railPath } from './graph.js';
import { prefs } from './prefs.js';

// changeIdEl renders a short change id with jj's unique prefix emphasised.
export function changeIdEl(change) {
  const { prefix, rest } = shortChangeId(change);
  return h('span', { class: 'chg-id', title: change.changeId }, h('b', {}, prefix), rest);
}

// The graph is drawn on a grid: one cell per character of jj's text graph.
// LINE_H is also the height of a line of row text (style.css, .chg-line),
// so a row is exactly as tall as its graph and rails meet between rows.
const CELL_W = 8;
const LINE_H = 17;
const NODE_R = 3.5;
const SVG_NS = 'http://www.w3.org/2000/svg';

function svg(tag, attrs, ...children) {
  const el = document.createElementNS(SVG_NS, tag);
  for (const [name, value] of Object.entries(attrs)) el.setAttribute(name, value);
  el.append(...children);
  return el;
}

// nodeEl draws the mark of a change (or of a cut in the history) in its cell.
function nodeEl(cell) {
  const x = cell.col * CELL_W + CELL_W / 2;
  const y = cell.line * LINE_H + LINE_H / 2;
  const cls = 'node ' + cell.node;
  switch (cell.node) {
    case 'immutable':
      return svg('path', { class: cls, d: `M${x} ${y - 4}L${x + 4} ${y}L${x} ${y + 4}L${x - 4} ${y}Z` });
    case 'conflict':
      return svg('path', { class: cls, d: `M${x - 3} ${y - 3}L${x + 3} ${y + 3}M${x + 3} ${y - 3}L${x - 3} ${y + 3}` });
    case 'elided':
      return svg('path', { class: cls, d: `M${x - 3.5} ${y}q1.75 -3 3.5 0t3.5 0` });
    default: // "wc" and "normal" differ in colour only
      return svg('circle', { class: cls, cx: x, cy: y, r: cell.node === 'wc' ? NODE_R : NODE_R - 0.5 });
  }
}

// graphEl draws one change's slice of the graph (graph.js layout).
function graphEl(layout) {
  const width = Math.max(1, layout.cols) * CELL_W;
  const height = layout.lines * LINE_H;
  return svg('svg', { class: 'graph', width, height, viewBox: `0 0 ${width} ${height}`, 'aria-hidden': 'true' },
    svg('path', { class: 'rail', d: railPath(layout.cells, CELL_W, LINE_H, NODE_R) }),
    ...layout.cells.filter((c) => c.node).map(nodeEl));
}

// createChangesPanel wires up the panel in the page.
//   onPick(ref, {extend})       a row was clicked (extend = shift held); ref
//                               is the change's changeRef (format.js)
//   onRevset(revset)            a new revset was listed successfully
export function createChangesPanel({ onPick, onRevset }) {
  const listEl = document.getElementById('change-list');
  const form = document.getElementById('revset-form');
  const input = document.getElementById('revset');
  const errorEl = document.getElementById('revset-error');
  const messageEl = document.getElementById('range-error');
  const countEl = document.getElementById('changes-count');

  let changes = [];
  let truncated = false; // the revset has more changes than were listed
  // The "Immutable history" fold under the default list (fold.js). Whether
  // it is open is a preference; how many pages are shown starts over with
  // the page and survives an in-page Reload.
  let foldOpen = prefs.get('changes.immutable', '0') === '1';
  let foldPages = 1;
  let foldInfo = null; // the last response's `immutable`
  let revset = ''; // the revset the list shows ('' = jj's default)
  let selected = new Set();
  let lastError = ''; // jj's message for the last rejected revset
  let seq = 0;

  // The range message floats over the list; a click anywhere on it clears it.
  messageEl.addEventListener('click', () => {
    messageEl.hidden = true;
  });

  form.addEventListener('submit', async (ev) => {
    ev.preventDefault();
    if (await load(input.value.trim())) onRevset(revset);
  });
  input.addEventListener('keydown', (ev) => {
    if (ev.key !== 'Escape') return;
    // Esc gives up the edit: back to what the list shows.
    input.value = revset;
    errorEl.hidden = true;
    input.blur();
  });

  // Shift-click would otherwise select the text between the two rows.
  listEl.addEventListener('mousedown', (ev) => {
    if (ev.shiftKey) ev.preventDefault();
  });
  listEl.addEventListener('click', (ev) => {
    const fold = ev.target.closest('button[data-fold]');
    if (fold) {
      if (fold.dataset.fold === 'more') {
        foldPages++;
      } else {
        foldOpen = !foldOpen;
        foldPages = 1;
        prefs.set('changes.immutable', foldOpen ? '1' : '0');
      }
      load();
      return;
    }
    const row = ev.target.closest('.chg');
    if (row) onPick(row.dataset.id, { extend: ev.shiftKey });
  });
  listEl.addEventListener('keydown', (ev) => {
    if (ev.key !== 'Enter' && ev.key !== ' ') return;
    const row = ev.target.closest('.chg');
    if (!row) return;
    ev.preventDefault();
    onPick(row.dataset.id, { extend: ev.shiftKey });
  });

  // load lists `next` (default: the current revset again). A revset jj
  // rejects leaves the list as it was and shows jj's message under the box.
  async function load(next = revset) {
    const mine = ++seq;
    listEl.classList.add('busy');
    try {
      const res = await api.log(next, undefined, immutableDepth(next, foldOpen, foldPages));
      if (mine !== seq) return false;
      revset = next;
      changes = res.changes;
      foldInfo = res.immutable || null;
      truncated = Boolean(res.truncated);
      input.value = revset;
      errorEl.hidden = true;
      render();
      return true;
    } catch (err) {
      if (mine !== seq) return false;
      // jj's message, verbatim, as text.
      errorEl.textContent = err.message;
      errorEl.hidden = false;
      lastError = err.message;
      return false;
    } finally {
      if (mine === seq) listEl.classList.remove('busy');
    }
  }

  function render() {
    countEl.textContent = changes.length ? String(changes.length) + (truncated ? '+' : '') : '';
    if (changes.length === 0) {
      listEl.replaceChildren(h('div', { class: 'empty-note' }, 'No changes match this revset.'));
      return;
    }
    const now = Date.now();
    // Null when jj's graph is not in a style we can draw; rows then show
    // its text as it came.
    const layouts = layoutGraph(changes.map((c) => c.graph));
    const rows = changes.map((c, i) => row(c, now, layouts && layouts[i]));
    if (truncated) {
      rows.push(h('div', { class: 'empty-note more' },
        `Only the first ${changes.length} changes are listed. Narrow the revset above to see others.`));
    }
    const fold = foldRow(revset, foldInfo, foldOpen, truncated);
    if (fold) rows.push(foldEl(fold));
    listEl.replaceChildren(...rows);
  }

  // foldEl is the row under the list that opens and closes the older
  // immutable history, and asks for more of it. It sticks to the bottom of
  // the panel, so the way back is in reach however long the list gets.
  function foldEl(fold) {
    return h('div', { class: 'fold-row' },
      h('button', {
        type: 'button', class: 'fold-toggle', 'data-fold': 'toggle', 'aria-expanded': String(fold.expanded),
        title: fold.expanded ? 'Hide the older immutable changes again' : 'Show older immutable changes (trunk history, tagged releases)',
      }, 'Immutable history'),
      fold.more
        ? h('button', { type: 'button', class: 'fold-more', 'data-fold': 'more', title: 'Load the next page of older immutable changes' }, 'Show more')
        : null);
  }

  function row(c, now, layout) {
    const desc = firstLine(c.description);
    const who = c.author.name || c.author.email || '';
    const age = relativeAge(c.timestamp, now);
    const tags = [];
    for (const b of c.bookmarks) tags.push(h('span', { class: 'tag bookmark', title: 'bookmark' }, b));
    if (c.conflict) tags.push(h('span', { class: 'tag warn' }, 'conflict'));
    if (c.divergent) {
      // The change id no longer says which one this is; the commit id does.
      tags.push(h('span', { class: 'tag warn', title: `Divergent: several visible commits share this change id. This one is commit ${c.commitId}.` },
        `divergent ${c.commitId.slice(0, 8)}`));
    }
    if (c.empty) tags.push(h('span', { class: 'tag dim', title: 'This change has no diff' }, 'empty'));
    if (c.immutable) tags.push(h('span', { class: 'tag dim', title: 'Immutable (jj will not rewrite it)' }, 'immutable'));
    const meta = [who && h('span', { class: 'who' }, who), age && h('span', { class: 'age', title: c.timestamp }, age)].filter(Boolean);
    return h('div',
      {
        class: 'chg' + (c.workingCopy ? ' wc' : '') + (c.divergent ? ' divergent' : ''),
        role: 'option',
        tabindex: '0',
        'aria-selected': String(selected.has(changeRef(c))),
        dataset: { id: changeRef(c) },
        style: layout ? `height:${layout.lines * LINE_H}px` : null,
      },
      layout
        ? graphEl(layout)
        : h('span', { class: 'graph text', 'aria-hidden': 'true' }, (c.graph || []).map((g) => g.replace(/\s+$/, '')).join('\n')),
      h('div', { class: 'chg-body' },
        h('div', { class: 'chg-line' },
          c.workingCopy && h('span', { class: 'tag wc', title: 'The working copy' }, '@'),
          changeIdEl(c),
          h('span', { class: desc ? 'desc' : 'desc none', title: c.description || null }, desc || '(no description)')),
        h('div', { class: 'chg-line meta' }, meta, tags),
        // Lines jj drew below the change's own two, with their text
        // ("(elided revisions)").
        layout ? layout.labels.slice(2).map((label) => h('div', { class: 'chg-line label' }, label)) : null));
  }

  return {
    load,
    get changes() {
      return changes;
    },
    get revset() {
      return revset;
    },
    get lastError() {
      return lastError;
    },
    // showError puts text in the error box under the revset input.
    showError(text) {
      errorEl.textContent = text;
      errorEl.hidden = !text;
    },
    // setSelected highlights the rows with the given refs.
    setSelected(ids) {
      selected = new Set(ids);
      for (const el of listEl.querySelectorAll('.chg')) {
        el.setAttribute('aria-selected', String(selected.has(el.dataset.id)));
      }
      listEl.querySelector('.chg[aria-selected="true"]')?.scrollIntoView({ block: 'nearest' });
    },
    // showMessage puts a note above the list (a rejected range); '' clears.
    showMessage(text) {
      messageEl.textContent = text;
      messageEl.hidden = !text;
    },
  };
}
