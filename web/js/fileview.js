// One changed file: sticky header, lazily loaded body, unified or split
// table, and the bars that expand collapsed unchanged lines.
import { h } from './dom.js';
import { htmlText } from './anchor.js';
import { initialGaps, expandGap, segments, splitPairs, changePairs, changeBlocks, gapContaining, uncover, STEP, MIN_GAP } from './collapse.js';
import { withKey } from './help.js';
import { markPair } from './intraline.js';

const STATUS_NAMES = { A: 'Added', M: 'Modified', D: 'Deleted', R: 'Renamed', C: 'Copied' };

// Lines shown either side of a line that had to be dug out of a collapsed run.
const REVEAL = 20;

// Rough heights (style.css) for the size estimate of a file not yet drawn:
// the header with the section's borders, a code row (--line), a collapsed
// run's bar, a note.
const HEADER_PX = 36;
const LINE_PX = 20;
const GAP_PX = 24;
const NOTE_PX = 38;

// createFileView builds the view of one entry of /api/diff's file list.
//   fetchRows()        resolves to the /api/diff/file response
//   getView()          "unified" or "split"
//   viewed             the file starts marked viewed (and so collapsed)
//   changedSinceViewed it was marked viewed, but its diff has changed since:
//                      shown open and flagged, whatever it was before
//   onViewed(checked)  the reader ticked or unticked "Viewed"
//   onStale()          the rows fetched are not the diff the list described
//   restore            getState() of the view this one replaces after a
//                      reload: collapsed always carries over, expansions
//                      only if the file's diff (sig) is unchanged
//   comments           the comments controller (comments.js), or null: the
//                      file attaches itself as a host and comments are drawn
//                      into its table
// The returned object is the file's API for navigation; see the bottom.
export function createFileView(info, { fetchRows, getView, viewed = false, changedSinceViewed = false, onViewed = () => {}, onStale = () => {}, restore = null, comments = null }) {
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
    stale: false, // the rows are of another diff than the list's entry (sig)
    index: { old: new Map(), new: new Map() }, // line number -> row index, per side
    text: { old: null, new: null }, // each side's lines as text, made on demand
    loading: null,
    drawn: 0, // <tr>s in the table now in the body (0: none, or released)
    released: false, // the table was dropped to save memory (release)
  };

  const wholeBtn = h('button', { type: 'button', class: 'whole', hidden: true, 'aria-pressed': 'false', title: withKey('Show every line of this file, or only the changes', 'expand') },
    // In a narrow header only the icon is left (style.css, container queries).
    h('span', { class: 'icon', 'aria-hidden': 'true' }, '↕'), h('span', { class: 'label' }, 'Whole file'));
  const toggleBtn = h('button', { type: 'button', class: 'toggle', title: withKey('Collapse or expand this file', 'collapse'), 'aria-label': `Collapse or expand ${info.path}`, 'aria-expanded': 'true' });
  const viewedBox = h('input', { type: 'checkbox' });
  const viewedLabel = h('label', { class: 'check viewed-toggle', title: withKey('Mark this file as viewed', 'viewed') }, viewedBox, ' Viewed');
  // Directory and file name are separate boxes so that, when space runs
  // out, the directory is what gets cut and the name stays readable.
  const slash = info.path.lastIndexOf('/') + 1;
  const pathEl = h('span', { class: 'path', title: info.oldPath ? `${info.oldPath} → ${info.path}` : info.path },
    info.oldPath ? [h('span', { class: 'old' }, info.oldPath), h('span', { class: 'arrow' }, '→')] : null,
    // <bdi>: the box is right-to-left so that it is cut at its left end,
    // the text inside stays left-to-right.
    slash ? h('span', { class: 'dir' }, h('bdi', {}, info.path.slice(0, slash))) : null,
    h('span', { class: 'name' }, info.path.slice(slash)));
  const changedTag = h('span', { class: 'tag warn changed-tag', hidden: !changedSinceViewed, title: 'You marked this file viewed, and its diff has changed since' }, 'changed since viewed');
  const langEl = h('span', { class: 'lang' });
  const header = h('div', { class: 'file-header' },
    toggleBtn,
    h('span', { class: 'badge ' + info.status, title: STATUS_NAMES[info.status] || info.status }, info.status),
    pathEl,
    statsEl(info),
    changedTag,
    langEl,
    h('span', { class: 'spacer' }),
    // Per-file actions; later phases add theirs (comments) here.
    h('span', { class: 'actions' }, wholeBtn, viewedLabel));
  const body = h('div', { class: 'file-body' });
  trackSideways(body);
  const el = h('section', { class: 'file', dataset: { path: info.path, status: info.status } }, header, body);

  // The file's part in the review (see comments.js for the contract).
  const layer = comments && comments.attach({
    el,
    header,
    body,
    path: info.path,
    sig: info.sig,
    plain: false,
    loaded: () => Boolean(state.data),
    // False while the table is released: there are no rows to draw into.
    drawn: () => !state.released,
    lines: sideText,
    trFor: (side, line) => {
      const row = state.index[side].get(line);
      if (row === undefined) return null;
      const cell = state.cells.get(`${row}:${side}`) || state.cells.get(`${row}:${side === 'old' ? 'new' : 'old'}`);
      return cell ? cell.closest('tr') : null;
    },
    toNew: (oldLine) => {
      const row = state.data && state.data.rows[state.index.old.get(oldLine)];
      return row && row.type === 'eq' ? row.newNo : 0;
    },
    split: () => layout() === 'split',
    refresh: () => {
      // Released: only the header's count (and whole-file comments) can be
      // drawn; the rest is when the table comes back (revive).
      if (!state.data || state.released) layer.decorate();
      else if (uncoverComments()) keepPosition(render);
      else layer.decorate();
    },
    reveal: () => setCollapsed(false),
  });
  if (layer) {
    header.querySelector('.stats').after(layer.count);
    header.querySelector('.actions').prepend(layer.button);
  }

  showPlaceholder('Loading…');

  // sideText is one side of the file as plain text, a string per line —
  // what a comment quotes and is later found again by.
  function sideText(side) {
    if (!state.data) return [];
    if (!state.text[side]) {
      const out = [];
      for (const row of state.data.rows) {
        if (side === 'old' ? row.oldNo : row.newNo) out.push(htmlText(side === 'old' ? row.oldHtml ?? row.newHtml : row.newHtml));
      }
      state.text[side] = out;
    }
    return state.text[side];
  }

  // uncoverComments opens the collapsed runs that hide a commented line (or
  // an open editor): a comment must never sit unseen behind an expand bar.
  // True if anything had to be opened.
  function uncoverComments() {
    if (!layer || !state.data || state.whole) return false;
    let opened = false;
    for (const need of layer.required()) {
      const first = state.index[need.side].get(need.line);
      const last = state.index[need.side].get(need.endLine);
      if (first === undefined || last === undefined) continue;
      // Only what is actually hidden is opened: an editor on a line that
      // is on screen must not make more code appear around it (and move
      // the line the reader just clicked).
      let hidden = false;
      for (let i = first; i <= last && !hidden; i++) hidden = Boolean(gapContaining(state.gaps, i));
      if (!hidden) continue;
      const gaps = uncover(state.gaps, first, last + 1);
      if (gaps !== state.gaps) {
        state.gaps = gaps;
        opened = true;
      }
    }
    return opened;
  }

  function showPlaceholder(text) {
    // Reserve roughly the height the diff will need so the page does not
    // jump around as files above the viewport load.
    const lines = Math.min(info.added + info.removed + 8, 40);
    body.replaceChildren(h('div', { class: 'placeholder', style: `min-height:${lines * 20}px` }, text));
    estimate(lines * 20);
  }

  // estimate tells style.css how tall this file is likely to be while it
  // is skipped off screen without ever having been drawn (content-
  // visibility): header plus a body of bodyPx. Only has to be close — it
  // decides the scrollbar and where files further down start until they
  // are drawn — and is ignored once the file has been on screen.
  function estimate(bodyPx) {
    el.style.setProperty('--est', `${Math.round(HEADER_PX + bodyPx)}px`);
  }

  const scroller = () => el.closest('#main');
  const isCollapsed = () => el.classList.contains('collapsed');

  function setCollapsed(collapsed) {
    if (collapsed === isCollapsed()) return;
    if (!collapsed) revive(); // released while folded away
    el.classList.toggle('collapsed', collapsed);
    toggleBtn.setAttribute('aria-expanded', String(!collapsed));
    // Collapsing a file whose header was stuck would otherwise leave the
    // reader somewhere in the middle of the next file.
    const s = scroller();
    if (collapsed && s && el.getBoundingClientRect().top < s.getBoundingClientRect().top) {
      el.scrollIntoView({ block: 'start' });
    }
  }
  toggleBtn.addEventListener('click', () => setCollapsed(!isCollapsed()));

  function setViewed(on) {
    viewedBox.checked = on;
    el.classList.toggle('viewed', on);
    if (on) changedTag.hidden = true; // seen again
  }
  viewedBox.addEventListener('change', () => {
    setViewed(viewedBox.checked);
    onViewed(viewedBox.checked);
  });

  function showWhole() {
    wholeBtn.setAttribute('aria-pressed', String(state.whole));
    wholeBtn.querySelector('.label').textContent = state.whole ? 'Changes only' : 'Whole file';
  }

  function toggleWhole() {
    if (!state.data || wholeBtn.hidden) return;
    state.whole = !state.whole;
    if (state.whole) {
      state.savedGaps = state.gaps;
      state.gaps = [];
    } else {
      state.gaps = state.savedGaps;
    }
    showWhole();
    keepPosition(render);
  }
  wholeBtn.addEventListener('click', toggleWhole);

  // headerLine is the viewport y just below this file's header, wherever
  // the header currently is (stuck to the top of the pane, or not yet).
  function headerLine() {
    const s = scroller();
    const top = s ? s.getBoundingClientRect().top : 0;
    return Math.max(top, el.getBoundingClientRect().top) + header.offsetHeight;
  }

  // anchor describes the first code row showing below the header:
  // {row, side, line, offset}, offset being how far below the header line
  // its top is (negative when partly covered). Null when no rows show.
  function anchor() {
    const tbody = body.querySelector('tbody');
    if (!tbody || isCollapsed()) return null;
    const limit = headerLine();
    const trs = tbody.children;
    let lo = 0;
    let hi = trs.length;
    while (lo < hi) {
      const mid = (lo + hi) >> 1;
      // A row counts as showing only with a whole pixel below the header:
      // placing a row leaves it a fraction of a pixel off, and that must
      // not make its neighbour the anchor next time.
      if (trs[mid].getBoundingClientRect().bottom <= limit + 1) lo = mid + 1;
      else hi = mid;
    }
    for (let i = lo; i < trs.length; i++) {
      const cell = trs[i].querySelector('td.code.new[data-row]') || trs[i].querySelector('td.code[data-row]');
      if (!cell) continue; // a gap bar
      const row = Number(cell.dataset.row);
      const r = state.data.rows[row];
      return {
        row,
        side: r.newNo ? 'new' : 'old',
        line: r.newNo || r.oldNo,
        offset: trs[i].getBoundingClientRect().top - limit,
        // How far into the row the header line is, as a share of the row's
        // height: what to keep when a re-render changes that height.
        // (null when the row starts below the line, e.g. after a gap bar).
        into: trs[i].getBoundingClientRect().top < limit
          ? (limit - trs[i].getBoundingClientRect().top) / Math.max(1, trs[i].getBoundingClientRect().height)
          : null,
      };
    }
    return null;
  }

  // nearestCell returns the rendered code cell of `row`, or of the closest
  // row that is not hidden in a gap.
  function nearestCell(row) {
    const exact = state.cells.get(`${row}:new`) || state.cells.get(`${row}:old`);
    if (exact) return exact;
    let best = null;
    for (const cell of state.cells.values()) {
      const dist = Math.abs(Number(cell.dataset.row) - row);
      if (!best || dist < best.dist) best = { cell, dist };
    }
    return best && best.cell;
  }

  // placeRow scrolls so that `row` (or its nearest shown neighbour) sits
  // `offset` px below the stuck header. False if there is nothing to place.
  // With `into` (see anchor) the row keeps the same share of itself above
  // the header line instead: a wrapped line that was half read stays half
  // read when unwrapping makes it a fraction as tall, rather than leaving
  // the screen.
  function placeRow(row, offset, into = null) {
    const s = scroller();
    const cell = nearestCell(row);
    if (!s || !cell) return false;
    if (into !== null) offset = -into * cell.closest('tr').getBoundingClientRect().height;
    s.scrollTop += cell.getBoundingClientRect().top - (s.getBoundingClientRect().top + header.offsetHeight + offset);
    return true;
  }

  // keepPosition runs a re-render while holding the line the reader is
  // looking at still: rows appearing or vanishing above it would otherwise
  // leave them somewhere else entirely (or in another file).
  function keepPosition(rerender) {
    const s = scroller();
    if (!s) return rerender();
    const view = s.getBoundingClientRect();
    const box = el.getBoundingClientRect();
    if (box.bottom <= view.top || box.top >= view.bottom) return rerender();
    const at = anchor();
    // Not stuck yet: the header itself is the thing to hold still.
    const stuck = box.top <= view.top;
    const headerTop = box.top;
    rerender();
    if (at && stuck) placeRow(at.row, at.offset, at.into);
    else if (!stuck) s.scrollTop += el.getBoundingClientRect().top - headerTop;
    else el.scrollIntoView({ block: 'start' });
  }

  // rowFor maps (side, line) to a row index: the row with that line number,
  // or the last one before it if the file is shorter now. -1 if no rows.
  function rowFor(side, line) {
    const key = side === 'old' ? 'oldNo' : 'newNo';
    let best = -1;
    const rows = state.data ? state.data.rows : [];
    for (let i = 0; i < rows.length; i++) {
      const no = rows[i][key];
      if (!no) continue;
      if (no > line) break;
      best = i;
    }
    return best >= 0 ? best : rows.length ? 0 : -1;
  }

  // reveal makes sure `row` is rendered, opening a window in the collapsed
  // run that hides it. Returns true if the table was rebuilt.
  function reveal(row) {
    const gap = gapContaining(state.gaps, row);
    if (!gap) return false;
    const pieces = [
      { start: gap.start, end: row - REVEAL },
      { start: row + REVEAL + 1, end: gap.end },
    ].filter((g) => g.end - g.start >= MIN_GAP);
    state.gaps.splice(state.gaps.indexOf(gap), 1, ...pieces);
    render();
    return true;
  }

  // scrollToLine brings a line under the header, loading nothing: call
  // load() first. With no such line (binary, empty) it shows the file top.
  function scrollToLine(side, line, offset = 0) {
    const row = line ? rowFor(side, line) : -1;
    if (row < 0) {
      el.scrollIntoView({ block: 'start' });
      return;
    }
    setCollapsed(false);
    reveal(row);
    if (!placeRow(row, offset)) el.scrollIntoView({ block: 'start' });
  }

  // hunks returns every change block, top to bottom, as {top, rows}: its
  // first <tr> and all of its <tr>s.
  function hunks() {
    if (isCollapsed()) return [];
    const out = [];
    for (const block of changeBlocks(state.types)) {
      const rows = new Set();
      for (let i = block.start; i < block.end; i++) {
        const cell = state.cells.get(`${i}:old`) || state.cells.get(`${i}:new`);
        if (cell) rows.add(cell.closest('tr'));
      }
      if (rows.size) out.push({ top: rows.values().next().value, rows: [...rows] });
    }
    return out;
  }

  body.addEventListener('click', (ev) => {
    const btn = ev.target.closest('button[data-dir]');
    if (btn) expand(btn.closest('tr.gap'), btn.dataset.dir);
  });

  function load() {
    revive();
    if (!state.loading) {
      state.loading = fetchRows().then(
        (data) => {
          state.data = data;
          state.types = data.rows.map((r) => r.type);
          state.gaps = initialGaps(state.types);
          scanLineEndings(data);
          wholeBtn.hidden = state.gaps.length === 0;
          // Rows are fetched by commit id, so they should be exactly what
          // the list described. If they are not, nothing remembered about
          // this file — expansions, the viewed mark — is about these rows.
          state.stale = Boolean(info.sig && data.sig && data.sig !== info.sig);
          if (state.stale) {
            setViewed(false);
            setCollapsed(false);
            onStale();
          } else if (restore && restore.loaded && restore.sig === info.sig) {
            // Same diff as before the reload: same rows, so the reader's
            // expansions still fit.
            state.gaps = restore.gaps;
            state.savedGaps = restore.savedGaps;
            state.whole = restore.whole;
            showWhole();
          }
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
    // A released file stays released through a redraw (a change of layout
    // redraws every file); revive draws it as things then are.
    if (!data || state.released) return;
    const notes = [];
    if (state.stale) notes.push('This file changed after the file list was loaded; counts above may not match. Reload to bring everything up to date.');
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
    uncoverComments();
    let bodyPx = notes.length * NOTE_PX;
    state.drawn = 0;
    if (data.rows.length > 0) {
      const table = buildTable();
      // Unwrapped, a code row is exactly one line high; wrapped, at least.
      for (const tr of table.tBodies[0].rows) bodyPx += tr.classList.contains('gap') ? GAP_PX : LINE_PX;
      state.drawn = table.tBodies[0].rows.length;
      children.push(table);
    }
    estimate(bodyPx);
    if (layer) layer.hold();
    body.replaceChildren(...children);
    if (layer) layer.decorate();
  }

  // release drops the table of a file that is far from the viewport, so
  // that a big diff does not keep every file it has ever shown as live DOM
  // (diffpane.js decides when; the rows themselves stay in state.data). A
  // block of the height the file has in the page takes the table's place,
  // and revive — called by everything that needs rows: load, uncollapse —
  // draws it again exactly as it was: gaps and whole-file are state, and
  // comments are drawn from the review. Returns the number of table rows
  // let go: 0 if there was nothing to drop, or something in the body
  // would be lost with it (a comment card or editor: an editor holds the
  // caret and unsaved text; part of the reader's text selection).
  function release() {
    if (!state.data || state.released || state.drawn === 0) return 0;
    if (body.querySelector('.cmt-card')) return 0;
    const sel = typeof getSelection === 'function' ? getSelection() : null;
    if (sel && !sel.isCollapsed && sel.containsNode(body, true)) return 0;
    // The body's height as the page has it. For a file skipped off screen
    // (content-visibility) measuring the body would lay its table out just
    // to throw it away, so there the section's box — the height the page
    // is laid out with — less the header's stands in; that only has to be
    // close, as the estimate does.
    let height = 0;
    if (!isCollapsed()) {
      const skipped = body.checkVisibility ? !body.checkVisibility({ contentVisibilityAuto: true }) : false;
      height = skipped ? Math.max(0, el.offsetHeight - HEADER_PX) : body.offsetHeight;
    }
    const dropped = state.drawn;
    state.released = true;
    state.drawn = 0;
    state.cells.clear();
    body.replaceChildren(h('div', { class: 'placeholder', style: height ? `height:${height}px` : null }));
    return dropped;
  }

  function revive() {
    if (!state.released) return;
    state.released = false;
    render();
  }

  // scanLineEndings finds each side's last line and whether the file mixes
  // CRLF with LF. A final line without any newline counts as neither.
  function scanLineEndings(data) {
    let cr = 0;
    let lf = 0;
    data.rows.forEach((row, i) => {
      if (row.oldNo) {
        state.lastOld = i;
        state.index.old.set(row.oldNo, i);
      }
      if (row.newNo) {
        state.lastNew = i;
        state.index.new.set(row.newNo, i);
      }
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
    state.drawn += revealed.length + restRow.length - 1;
    // Comments on the lines that just appeared need drawing.
    if (layer) layer.decorate();
  }

  setViewed(viewed);
  // A file that changed since it was viewed has something new to show, so
  // it opens even if it was collapsed before the reload.
  if (!changedSinceViewed && (restore ? restore.collapsed : viewed)) setCollapsed(true);
  // The header's comment count and whole-file comments do not wait for the
  // rows to load.
  if (layer) layer.decorate();

  return {
    el,
    info,
    header,
    load, // fetch and draw the rows (once); resolves when drawn
    render, // redraw, e.g. after the layout changed
    release, // drop the table of a file far away; returns rows let go
    revive, // draw it again (load does too)
    drawn: () => state.drawn, // table rows in the DOM now
    isCollapsed,
    setCollapsed,
    setViewed, // tick/untick without calling onViewed
    isViewed: () => viewedBox.checked,
    // sig of the diff the reader is actually shown: the loaded rows' own,
    // else the list's. Viewed marks are stored against it.
    sig: () => (state.data && state.data.sig) || info.sig,
    toggleWhole,
    anchor,
    placeRow,
    scrollToLine,
    hunks,
    // getState is what a replacement view needs as `restore`.
    getState: () => ({
      sig: info.sig,
      loaded: Boolean(state.data),
      collapsed: isCollapsed(),
      whole: state.whole,
      gaps: state.gaps,
      savedGaps: state.savedGaps,
    }),
  };
}

// trackSideways keeps .sideways on a file body while it is scrolled
// sideways at all: only then are the unified table's line numbers and
// markers made sticky (style.css says why). Class changes only on the
// switch between scrolled and not, never per scroll event.
export function trackSideways(body) {
  body.addEventListener('scroll', () => {
    const on = body.scrollLeft > 0;
    if (on !== body.classList.contains('sideways')) body.classList.toggle('sideways', on);
  }, { passive: true });
}

function statsEl(info) {
  const parts = [];
  if (info.added) parts.push(h('span', { class: 'added' }, `+${info.added}`));
  if (info.added && info.removed) parts.push(' ');
  if (info.removed) parts.push(h('span', { class: 'removed' }, `−${info.removed}`));
  if (info.binary) parts.push('binary');
  return h('span', { class: 'stats' }, parts);
}
