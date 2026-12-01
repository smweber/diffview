// The plain code view: one file at a revision, highlighted, with line
// numbers — an unchanged file of the selection, or (symbol navigation) any
// file at the commit a lookup was made in. It uses the diff view's markup (section.file, table.diff)
// so rows are addressable and styled the same way.
import { htmlText } from './anchor.js';
import { api } from './api.js';
import { h } from './dom.js';
import { trackSideways } from './fileview.js';
import { withKey } from './help.js';

// createCodeView manages #codeview. onBack() is called by "Back to diff";
// comments is the comments controller (comments.js), which the view joins
// as a host so that lines of unchanged files can be commented on too.
export function createCodeView({ onBack, comments = null }) {
  const root = document.getElementById('codeview');
  let shown = null; // {rev, path}
  let loaded = false; // its lines are drawn
  let seq = 0;

  // show loads and draws path at rev. Resolves true once drawn. With
  // `other` the revision is not the selection's newest commit (the old
  // side of the diff, say): the header says which, and there are no
  // comments — a comment made here would be anchored to the wrong content.
  async function show(rev, path, { other = false } = {}) {
    const mine = ++seq;
    shown = { rev, path };
    loaded = false;
    const commentable = comments && !other;
    const back = h('button', { type: 'button', class: 'back', title: withKey('Back to the diff', 'escape') }, '← Back to diff');
    back.addEventListener('click', onBack);
    const langEl = h('span', { class: 'lang' });
    const header = h('div', { class: 'file-header' },
      back,
      h('span', { class: 'path', title: path },
        path.includes('/') ? h('span', { class: 'dir' }, h('bdi', {}, path.slice(0, path.lastIndexOf('/') + 1))) : null,
        h('span', { class: 'name' }, path.slice(path.lastIndexOf('/') + 1))),
      other
        ? h('span', { class: 'tag dim', title: `This is the file as it is in commit ${rev} — not the newest commit of the selection (comments are off here)` }, `at ${rev.slice(0, 8)}`)
        : h('span', { class: 'tag dim', title: 'This file is not changed in the selection' }, 'unchanged'),
      langEl,
      h('span', { class: 'spacer' }));
    const body = h('div', { class: 'file-body' }, h('div', { class: 'placeholder' }, 'Loading…'));
    trackSideways(body); // pinned line numbers when scrolled sideways (style.css)
    const section = h('section', { class: 'file plain', dataset: { path } }, header, body);
    root.replaceChildren(section);
    root.hidden = false;
    let lines = null; // the file's text once loaded
    const layer = commentable && comments.attach({
      el: section,
      header,
      body,
      path,
      sig: '',
      plain: true,
      loaded: () => lines !== null,
      lines: () => lines || [],
      trFor: (side, line) => (side === 'new' && lines !== null ? rowAt(line) : null),
      toNew: () => 0,
      split: () => false,
      refresh: () => layer.decorate(),
      reveal: () => {},
    });
    if (layer) header.append(layer.count, h('span', { class: 'actions' }, layer.button));
    try {
      const data = await api.file(rev, path);
      if (mine !== seq) return false;
      langEl.textContent = data.lang || '';
      root.firstElementChild.dataset.lang = data.lang || '';
      if (data.binary) body.replaceChildren(h('div', { class: 'note' }, 'Binary file not shown.'));
      else if (data.lines.length === 0) body.replaceChildren(h('div', { class: 'note' }, 'Empty file.'));
      else body.replaceChildren(table(data));
      lines = data.binary ? [] : data.lines.map(htmlText);
      if (layer) layer.decorate();
      loaded = true;
      return true;
    } catch (err) {
      if (mine !== seq) return false;
      body.replaceChildren(h('div', { class: 'note error' }, `Could not load this file: ${err.message}`));
      return false;
    }
  }

  function table(data) {
    const digits = String(data.lines.length).length;
    const last = data.lines.length - 1;
    const tbody = h('tbody');
    data.lines.forEach((html, i) => {
      const code = h('td', { class: 'code new' + (data.noEol && i === last ? ' noeol' : ''), dataset: { row: i, side: 'new' } });
      // The HTML comes from our own server, which escapes all file content.
      code.innerHTML = html;
      tbody.append(h('tr', { class: 'row', dataset: { row: i } },
        h('td', { class: 'ln new', dataset: { side: 'new', line: i + 1 } }), code));
    });
    return h('table', { class: 'diff unified plain', style: `--ln-digits:${digits}` },
      h('colgroup', {}, h('col', { class: 'ln' }), h('col')), tbody);
  }

  // rowAt returns the <tr> of a 1-based line, or null.
  function rowAt(line) {
    return root.querySelector(`tr.row[data-row="${Number(line) - 1}"]`);
  }

  // topLine is the first line at or below viewport position y.
  function topLine(y) {
    const rows = root.querySelectorAll('tr.row');
    let lo = 0;
    let hi = rows.length;
    while (lo < hi) {
      const mid = (lo + hi) >> 1;
      if (rows[mid].getBoundingClientRect().bottom <= y) lo = mid + 1;
      else hi = mid;
    }
    return lo < rows.length ? lo + 1 : null;
  }

  return {
    show,
    hide() {
      seq++;
      shown = null;
      loaded = false;
      root.hidden = true;
      root.replaceChildren();
    },
    get shown() {
      return shown;
    },
    get loaded() {
      return loaded;
    },
    get header() {
      return root.querySelector('.file-header');
    },
    rowAt,
    topLine,
  };
}
