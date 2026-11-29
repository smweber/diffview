// One changed file: sticky header, lazily loaded body, unified or split
// table, and the bars that expand collapsed unchanged lines.
import { h } from './dom.js';
import { initialGaps, expandGap, segments, splitPairs, changePairs, STEP } from './collapse.js';
import { markPair } from './intraline.js';

const STATUS_NAMES = { A: 'Added', M: 'Modified', D: 'Deleted', R: 'Renamed', C: 'Copied' };

// createFileView returns {el, load, render} for one entry of /api/diff's
// file list. `fetchRows()` resolves to the /api/diff/file response and
// `getView()` returns "unified" or "split".
export function createFileView(info, { fetchRows, getView }) {
  const state = {
    data: null, // /api/diff/file response once loaded
    types: [], // row types, the input to the collapse helpers
    gaps: [], // currently hidden row ranges
    whole: false, // "show whole file" is on
    savedGaps: [], // gaps to return to when whole-file is switched off
    cells: new Map(), // "row:side" -> rendered code cell
    lastOld: -1, // index of the row holding the last old / new line
    lastNew: -1,
    mixedEol: false, // some lines end in CRLF and some do not
    loading: null,
  };

  const wholeBtn = h('button', { type: 'button', class: 'whole', hidden: true, 'aria-pressed': 'false' }, 'Whole file');
  const toggleBtn = h('button', { type: 'button', class: 'toggle', title: 'Collapse or expand this file', 'aria-label': `Collapse or expand ${info.path}`, 'aria-expanded': 'true' });
  const pathEl = h('span', { class: 'path', title: info.path },
    info.oldPath ? [h('span', { class: 'old' }, info.oldPath), h('span', { class: 'arrow' }, '→'), info.path] : info.path);
  const langEl = h('span', { class: 'lang' });
  const header = h('div', { class: 'file-header' },
    toggleBtn,
    h('span', { class: 'badge ' + info.status, title: STATUS_NAMES[info.status] || info.status }, info.status),
    pathEl,
    statsEl(info),
    langEl,
    h('span', { class: 'spacer' }),
    wholeBtn);
  const body = h('div', { class: 'file-body' });
  const el = h('section', { class: 'file', dataset: { path: info.path, status: info.status } }, header, body);

  showPlaceholder('Loading…');

  function showPlaceholder(text) {
    // Reserve roughly the height the diff will need so the page does not
    // jump around as files above the viewport load.
    const lines = Math.min(info.added + info.removed + 8, 40);
    body.replaceChildren(h('div', { class: 'placeholder', style: `min-height:${lines * 20}px` }, text));
  }

  function toggleCollapsed() {
    const collapsed = el.classList.toggle('collapsed');
    toggleBtn.setAttribute('aria-expanded', String(!collapsed));
    // Collapsing a file whose header was stuck would otherwise leave the
    // reader somewhere in the middle of the next file.
    const scroller = el.closest('#main');
    if (collapsed && scroller && el.getBoundingClientRect().top < scroller.getBoundingClientRect().top) {
      el.scrollIntoView({ block: 'start' });
    }
  }
  toggleBtn.addEventListener('click', toggleCollapsed);

  wholeBtn.addEventListener('click', () => {
    state.whole = !state.whole;
    if (state.whole) {
      state.savedGaps = state.gaps;
      state.gaps = [];
    } else {
      state.gaps = state.savedGaps;
    }
    wholeBtn.setAttribute('aria-pressed', String(state.whole));
    wholeBtn.textContent = state.whole ? 'Changes only' : 'Whole file';
    keepPosition(render);
  });

  // keepPosition runs a re-render while holding the line the reader is
  // looking at still: rows appearing or vanishing above it would otherwise
  // leave them somewhere else entirely (or in another file).
  function keepPosition(rerender) {
    const scroller = el.closest('#main');
    if (!scroller) return rerender();
    const view = scroller.getBoundingClientRect();
    const box = el.getBoundingClientRect();
    if (box.bottom <= view.top || box.top >= view.bottom) return rerender();

    // Anchor: the first code row below the sticky header.
    const limit = Math.max(view.top, box.top) + header.offsetHeight;
    let anchor = null;
    for (const cell of state.cells.values()) {
      const top = cell.getBoundingClientRect().top;
      if (top >= limit && (!anchor || top < anchor.top)) anchor = { row: Number(cell.dataset.row), top };
    }
    rerender();
    let target = null;
    if (anchor) {
      // The anchor row may now be hidden in a gap; use the nearest shown row.
      for (const cell of state.cells.values()) {
        const dist = Math.abs(Number(cell.dataset.row) - anchor.row);
        if (!target || dist < target.dist) target = { cell, dist };
      }
    }
    if (target) scroller.scrollTop += target.cell.getBoundingClientRect().top - anchor.top;
    else el.scrollIntoView({ block: 'start' });
  }

  body.addEventListener('click', (ev) => {
    const btn = ev.target.closest('button[data-dir]');
    if (btn) expand(btn.closest('tr.gap'), btn.dataset.dir);
  });

  function load() {
    if (!state.loading) {
      state.loading = fetchRows().then(
        (data) => {
          state.data = data;
          state.types = data.rows.map((r) => r.type);
          state.gaps = initialGaps(state.types);
          scanLineEndings(data);
          wholeBtn.hidden = state.gaps.length === 0;
          // No label when only a note is shown (binary, mode-only, rename, empty).
          langEl.textContent = data.rows.length > 0 ? data.lang || '' : '';
          // chroma.css scopes a few per-language colour fixes on this.
          el.dataset.lang = data.lang || '';
          render();
        },
        (err) => {
          state.loading = null;
          const retry = h('button', { type: 'button' }, 'Retry');
          retry.addEventListener('click', () => {
            showPlaceholder('Loading…');
            load();
          });
          body.replaceChildren(h('div', { class: 'note error' }, `Could not load this file: ${err.message} `, retry));
        },
      );
    }
    return state.loading;
  }

  function render() {
    const data = state.data;
    if (!data) return;
    const notes = [];
    if (data.oldMode && data.newMode && data.oldMode !== data.newMode) {
      notes.push(`Mode changed: ${data.oldMode} → ${data.newMode}`);
    }
    if (data.binary) {
      notes.push('Binary file not shown.');
    } else if (data.rows.length === 0) {
      if (data.status === 'R') notes.push('File renamed without changes.');
      else if (data.status === 'C') notes.push('File copied without changes.');
      else if (data.status === 'A' || data.status === 'D') notes.push('Empty file.');
      else if (notes.length === 0) notes.push('No content changes.');
    }
    const children = notes.map((n) => h('div', { class: 'note' }, n));
    if (data.rows.length > 0) children.push(buildTable());
    body.replaceChildren(...children);
  }

  // scanLineEndings finds each side's last line and whether the file mixes
  // CRLF with LF. A final line without any newline counts as neither.
  function scanLineEndings(data) {
    let cr = 0;
    let lf = 0;
    data.rows.forEach((row, i) => {
      if (row.oldNo) state.lastOld = i;
      if (row.newNo) state.lastNew = i;
    });
    data.rows.forEach((row, i) => {
      if (row.oldNo && !(data.oldNoEol && i === state.lastOld)) row.oldCr ? cr++ : lf++;
      if (row.newNo && !(data.newNoEol && i === state.lastNew)) row.newCr ? cr++ : lf++;
    });
    state.mixedEol = cr > 0 && lf > 0;
  }

  // A file that is all additions or all deletions has nothing to put side by
  // side, so it keeps the single-column layout in split mode too.
  function layout() {
    const oneSided = state.types.every((t) => t === 'add') || state.types.every((t) => t === 'del');
    return getView() === 'split' && !oneSided ? 'split' : 'unified';
  }

  function buildTable() {
    const split = layout() === 'split';
    state.cells.clear();
    const rows = state.data.rows;
    const last = rows[rows.length - 1];
    const digits = String(Math.max(last.oldNo || 0, last.newNo || 0, rows.length)).length;
    const tbody = h('tbody');
    for (const seg of segments(rows.length, state.gaps)) {
      tbody.append(...(seg.gap ? [gapRow(seg.gap)] : rowEls(seg.start, seg.end)));
    }
    const cols = split
      ? [h('col', { class: 'ln' }), h('col'), h('col', { class: 'ln' }), h('col')]
      : [h('col', { class: 'ln' }), h('col', { class: 'ln' }), h('col')];
    const table = h('table', { class: 'diff ' + (split ? 'split' : 'unified'), style: `--ln-digits:${digits}` },
      h('colgroup', {}, cols), tbody);
    for (const [del, add] of changePairs(state.types)) {
      const delCell = state.cells.get(`${del}:old`);
      const addCell = state.cells.get(`${add}:new`);
      if (delCell && addCell) markPair(delCell, addCell);
    }
    return table;
  }

  function rowEls(start, end) {
    if (layout() === 'split') {
      return splitPairs(state.types, start, end).map(({ left, right }) =>
        h('tr', { class: 'row' }, sideCells(left, 'old'), sideCells(right, 'new')));
    }
    const out = [];
    for (let i = start; i < end; i++) {
      const row = state.data.rows[i];
      const cls = row.type === 'eq' ? '' : ' ' + row.type;
      out.push(h('tr', { class: 'row' + cls, dataset: { row: i } },
        lineCell('old', row.oldNo, cls),
        lineCell('new', row.newNo, cls),
        codeCell(i, row.type === 'del' ? 'old' : 'new')));
    }
    return out;
  }

  // sideCells builds the line-number and code cells for one half of a split
  // row; index is null where that side has nothing.
  function sideCells(index, side) {
    if (index === null) {
      return [h('td', { class: `ln ${side} empty` }), h('td', { class: `code ${side} empty` })];
    }
    const row = state.data.rows[index];
    const cls = row.type === 'eq' ? '' : ' ' + row.type;
    return [lineCell(side, side === 'old' ? row.oldNo : row.newNo, cls), codeCell(index, side)];
  }

  // Line-number cells carry side + line so later features (comments, links)
  // can address any line as (file path, side, line).
  function lineCell(side, no, cls) {
    return h('td', { class: `ln ${side}${cls}`, dataset: { side, line: no || '' } });
  }

  function codeCell(index, side) {
    const row = state.data.rows[index];
    const cls = row.type === 'eq' ? '' : ' ' + row.type;
    const td = h('td', { class: `code ${side}${cls}`, dataset: { row: index, side } });
    // The HTML comes from our own server, which escapes all file content.
    td.innerHTML = (side === 'old' ? row.oldHtml ?? row.newHtml : row.newHtml) ?? '';
    const old = side === 'old';
    if (old ? state.data.oldNoEol && index === state.lastOld : state.data.newNoEol && index === state.lastNew) {
      td.classList.add('noeol');
    }
    // Line endings are only worth showing on changed lines of a file that
    // mixes them — e.g. when the ending is the whole change.
    if (state.mixedEol && row.type !== 'eq' && (old ? row.oldCr : row.newCr)) td.classList.add('cr');
    state.cells.set(`${index}:${side}`, td);
    return td;
  }

  function gapRow(gap) {
    const size = gap.end - gap.start;
    const total = state.data.rows.length;
    const buttons = [];
    // "Down" continues the code above the gap, so it needs code above; same
    // for "up" and code below. Small gaps get the one button only: a step
    // that leaves a few lines behind another bar is just an extra click.
    const stepwise = size > 2 * STEP;
    if (stepwise && gap.start > 0) {
      buttons.push(h('button', { type: 'button', 'data-dir': 'down', title: `Show ${STEP} more lines below the code above` }, `↓ ${STEP}`));
    }
    if (stepwise && gap.end < total) {
      buttons.push(h('button', { type: 'button', 'data-dir': 'up', title: `Show ${STEP} more lines above the code below` }, `↑ ${STEP}`));
    }
    buttons.push(h('button', { type: 'button', class: 'all', 'data-dir': 'all', title: 'Show all of these lines' },
      `Show ${size} unchanged line${size === 1 ? '' : 's'}`));
    const tr = h('tr', { class: 'gap' },
      h('td', { colspan: layout() === 'split' ? 4 : 3 }, h('div', { class: 'gap-bar' }, buttons)));
    tr.gap = gap;
    return tr;
  }

  // expand reveals part of a gap in place, without rebuilding the table, so
  // the reader's scroll position holds.
  function expand(tr, dir) {
    const gap = tr.gap;
    const { reveal, rest } = expandGap(gap, dir);
    const at = state.gaps.indexOf(gap);
    if (at >= 0) state.gaps.splice(at, 1, ...(rest ? [rest] : []));
    const revealed = rowEls(reveal.start, reveal.end);
    const restRow = rest ? [gapRow(rest)] : [];
    if (rest && reveal.start === gap.start) tr.replaceWith(...revealed, ...restRow);
    else tr.replaceWith(...restRow, ...revealed);
  }

  return { el, info, load, render };
}

function statsEl(info) {
  const parts = [];
  if (info.added) parts.push(h('span', { class: 'added' }, `+${info.added}`));
  if (info.added && info.removed) parts.push(' ');
  if (info.removed) parts.push(h('span', { class: 'removed' }, `−${info.removed}`));
  if (info.binary) parts.push('binary');
  return h('span', { class: 'stats' }, parts);
}
