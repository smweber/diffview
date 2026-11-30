// Symbol navigation in the page: finding the name under the pointer or in
// the selection, asking the server about it, and showing the answers — a
// small popover while Ctrl/Cmd is held over a name, and a panel docked
// under the code listing definitions and uses. The pure parts are in
// symbols.js; where a result is shown is main.js's business (goTo).
//
// Gestures, none of which touch the line-number gutter (comments), text
// selection without a modifier, or the expand bars:
//   Ctrl/Cmd held over a name   the name is underlined; resting there
//                               shows what is known about it (never
//                               starts a language server)
//   Ctrl/Cmd+click a name       look it up: jump to its definition if
//                               there is exactly one, list the rest
//   d                           the same for the selected name, or the
//                               one under the pointer
import { api } from './api.js';
import { h } from './dom.js';
import { firstWord, groupByFile, jumpTarget, markParts, shortPath, wordAt } from './symbols.js';
import { toast } from './toast.js';

const HOVER_DELAY = 350; // ms the pointer rests on a name before the popover
const POP_LINES = 14; // lines of hover text the popover shows
const CODE_CELL = 'td.code[data-row]';

// createNav wires #main and builds the panel in #nav.
//   locate(cell)   {rev, path, line} of a code cell: the commit its text
//                  is from, the file's path there, the 1-based line; null
//                  if it has none
//   goTo(place)    show {rev, path, line}; resolves when it is on screen
//   enabled()      false while the page cannot navigate (nothing loaded,
//                  an overlay is up)
// Returns {act, close, isOpen, closePopover}.
export function createNav({ locate, goTo, enabled = () => true }) {
  const mainEl = document.getElementById('main');
  const panel = document.getElementById('nav');

  // ---- finding the word ----

  function caretAt(x, y) {
    if (document.caretPositionFromPoint) {
      const p = document.caretPositionFromPoint(x, y);
      return p && p.offsetNode ? { node: p.offsetNode, offset: p.offset } : null;
    }
    if (document.caretRangeFromPoint) {
      const r = document.caretRangeFromPoint(x, y);
      return r ? { node: r.startContainer, offset: r.startOffset } : null;
    }
    return null;
  }

  // cellOffset is the index into cell.textContent of a DOM position
  // inside the cell (the cell's text is spread over syntax spans).
  function cellOffset(cell, node, offset) {
    const r = document.createRange();
    r.selectNodeContents(cell);
    try {
      r.setEnd(node, offset);
    } catch {
      return 0;
    }
    return r.toString().length;
  }

  // rangeFor is the DOM range of text[start, end) of a cell.
  function rangeFor(cell, start, end) {
    const walker = document.createTreeWalker(cell, NodeFilter.SHOW_TEXT);
    const range = document.createRange();
    let at = 0;
    let begun = false;
    for (let n = walker.nextNode(); n; n = walker.nextNode()) {
      const next = at + n.data.length;
      if (!begun && start < next) {
        range.setStart(n, start - at);
        begun = true;
      }
      if (begun && end <= next) {
        range.setEnd(n, end - at);
        return range;
      }
      at = next;
    }
    return null;
  }

  function wordIn(cell, from, to) {
    const text = cell.textContent;
    const w = from === to ? wordAt(text, from) : firstWord(text, from, to);
    if (!w) return null;
    const range = rangeFor(cell, w.start, w.end);
    return range ? { cell, ...w, range } : null;
  }

  // wordAtPoint is the name drawn at a viewport position, or null.
  function wordAtPoint(x, y) {
    const el = document.elementFromPoint(x, y);
    const cell = el && el.closest ? el.closest(CODE_CELL) : null;
    if (!cell || !mainEl.contains(cell)) return null;
    const caret = caretAt(x, y);
    if (!caret || !cell.contains(caret.node)) return null;
    const at = cellOffset(cell, caret.node, caret.offset);
    const w = wordIn(cell, at, at);
    if (!w) return null;
    // The caret snaps to the nearest character, also from the empty space
    // after a line: the pointer has to be on the word itself.
    const on = [...w.range.getClientRects()].some((r) => x >= r.left - 1 && x <= r.right + 1 && y >= r.top - 1 && y <= r.bottom + 1);
    return on ? w : null;
  }

  // wordInSelection is the first name of the text selection (or at a
  // caret that a click left behind), if it is in a code cell.
  function wordInSelection() {
    const sel = window.getSelection();
    if (!sel || sel.rangeCount === 0) return null;
    const r = sel.getRangeAt(0);
    const startEl = r.startContainer.nodeType === 1 ? r.startContainer : r.startContainer.parentElement;
    const cell = startEl && startEl.closest ? startEl.closest(CODE_CELL) : null;
    if (!cell || !mainEl.contains(cell)) return null;
    const from = cellOffset(cell, r.startContainer, r.startOffset);
    let to = from;
    if (!sel.isCollapsed) to = cell.contains(r.endContainer) ? cellOffset(cell, r.endContainer, r.endOffset) : cell.textContent.length;
    return wordIn(cell, from, to);
  }

  // whereOf turns a word on screen into the request the server takes.
  function whereOf(w) {
    const at = locate(w.cell);
    if (!at || !at.rev || !at.path || !at.line) return null;
    return { rev: at.rev, path: at.path, line: at.line, col: w.start, name: w.word };
  }

  // ---- the underline and the popover (Ctrl/Cmd held) ----

  // The CSS Custom Highlight API draws on a range without touching the
  // cell's DOM (which the word diff and the comments also work on).
  // Without it the pointer cursor alone says "this is a link".
  const canHighlight = typeof CSS !== 'undefined' && Boolean(CSS.highlights) && typeof Highlight !== 'undefined';
  const pop = h('div', { class: 'nav-pop', role: 'tooltip', hidden: true });
  document.body.append(pop);

  let pointer = null; // {x, y}: where the pointer last was over the code
  let armed = null; // the word underlined now
  let hoverTimer = null;
  const peeks = new Map(); // request -> promise of the hover answer

  function setLink(w) {
    if (canHighlight) {
      if (w) CSS.highlights.set('nav-link', new Highlight(w.range));
      else CSS.highlights.delete('nav-link');
    }
    document.body.classList.toggle('nav-armed', Boolean(w));
  }

  function hidePop() {
    pop.hidden = true;
    pop.replaceChildren();
  }

  function disarm() {
    clearTimeout(hoverTimer);
    hoverTimer = null;
    if (armed) {
      armed = null;
      setLink(null);
    }
    hidePop();
  }

  function arm() {
    const w = enabled() && pointer ? wordAtPoint(pointer.x, pointer.y) : null;
    if (!w) {
      disarm();
      return;
    }
    // Still on the same name: nothing to redo (key repeat, small moves).
    if (armed && armed.cell === w.cell && armed.start === w.start && armed.cell.isConnected) return;
    disarm();
    armed = w;
    setLink(w);
    hoverTimer = setTimeout(() => peek(w), HOVER_DELAY);
  }

  // peek asks what is known about a name without starting anything.
  async function peek(w) {
    const where = whereOf(w);
    if (!where) return;
    const key = JSON.stringify(where);
    let asked = peeks.get(key);
    if (!asked) {
      asked = api.navHover({ ...where, passive: true });
      peeks.set(key, asked);
      asked.catch(() => peeks.delete(key));
      if (peeks.size > 60) peeks.delete(peeks.keys().next().value);
    }
    let res;
    try {
      res = await asked;
    } catch {
      return; // a tooltip that cannot be had is not worth a message
    }
    if (armed !== w || !w.cell.isConnected) return;
    showPop(w, res);
  }

  function showPop(w, res) {
    const kids = [];
    if (res.hover) {
      const lines = res.hover.split('\n');
      const text = lines.length > POP_LINES ? lines.slice(0, POP_LINES).join('\n') + '\n…' : res.hover;
      kids.push(h('pre', { class: 'nav-hover' }, text));
    } else {
      for (const item of res.items || []) {
        kids.push(h('div', { class: 'nav-pop-def' },
          snippetEl(item.text.trim(), res.name),
          h('span', { class: 'nav-pop-where' }, `${shortPath(item.path, 48)}:${item.line}`)));
      }
    }
    if (kids.length === 0) return; // nothing known: no empty box
    pop.replaceChildren(
      h('div', { class: 'nav-pop-head' }, engineEl(res), res.hover ? null : h('span', { class: 'nav-note' }, kids.length === 1 ? 'likely definition' : 'likely definitions')),
      ...kids,
      h('div', { class: 'nav-pop-foot' }, 'click: go to definition, list uses'));
    pop.hidden = false;
    // Under the name; above it if there is no room below.
    const rect = w.range.getBoundingClientRect();
    const box = pop.getBoundingClientRect();
    const left = Math.max(8, Math.min(rect.left, window.innerWidth - box.width - 8));
    let top = rect.bottom + 6;
    if (top + box.height > window.innerHeight - 8 && rect.top - box.height - 6 >= 8) top = rect.top - box.height - 6;
    pop.style.left = `${left}px`;
    pop.style.top = `${top}px`;
  }

  const modifier = (ev) => ev.ctrlKey || ev.metaKey;

  mainEl.addEventListener('mousemove', (ev) => {
    pointer = { x: ev.clientX, y: ev.clientY };
    if (modifier(ev)) arm();
    else if (armed) disarm();
  }, { passive: true });
  mainEl.addEventListener('mouseleave', () => {
    pointer = null;
    disarm();
  });
  mainEl.addEventListener('scroll', () => {
    if (armed) disarm();
  }, { passive: true });
  document.addEventListener('keydown', (ev) => {
    if ((ev.key === 'Control' || ev.key === 'Meta') && pointer) arm();
  });
  document.addEventListener('keyup', (ev) => {
    if (ev.key === 'Control' || ev.key === 'Meta') disarm();
  });
  window.addEventListener('blur', disarm);

  // With the modifier down on a name, the press must not start a text
  // selection (or, in Firefox, select the table cell); the click follows.
  mainEl.addEventListener('mousedown', (ev) => {
    if (ev.button === 0 && modifier(ev) && !ev.shiftKey && !ev.altKey && enabled() && wordAtPoint(ev.clientX, ev.clientY)) ev.preventDefault();
  });
  mainEl.addEventListener('click', (ev) => {
    if (ev.button !== 0 || !modifier(ev) || ev.shiftKey || ev.altKey || !enabled()) return;
    const w = wordAtPoint(ev.clientX, ev.clientY);
    if (!w) return;
    ev.preventDefault();
    lookup(w);
  });

  // ---- the panel ----

  const nameEl = h('code', { class: 'nav-name' });
  const againBtn = h('button', { type: 'button', class: 'nav-again', title: 'Ask again: the language server was still starting or slow to answer, or the request failed', hidden: true }, 'Look up again');
  const closeBtn = h('button', { type: 'button', class: 'close', 'aria-label': 'Close the symbol panel', title: 'Close (Esc)' }, '×');
  const body = h('div', { class: 'nav-body' });
  panel.replaceChildren(
    h('div', { class: 'panel-head' }, h('span', { class: 'nav-title' }, 'Symbol'), nameEl, h('span', { class: 'spacer' }), againBtn, closeBtn),
    body);

  let seq = 0;
  let current = null; // {where, def, refs, hover, errors, picked}

  function close() {
    seq++;
    current = null;
    panel.hidden = true;
    body.replaceChildren();
  }
  closeBtn.addEventListener('click', close);
  againBtn.addEventListener('click', () => current && run(current.where));

  // Up and down move between results, as in the file finder.
  panel.addEventListener('keydown', (ev) => {
    if (ev.key !== 'ArrowDown' && ev.key !== 'ArrowUp') return;
    const rows = [...body.querySelectorAll('button.nav-row')];
    if (rows.length === 0) return;
    const at = rows.indexOf(document.activeElement);
    const next = at < 0 ? 0 : (at + (ev.key === 'ArrowDown' ? 1 : -1) + rows.length) % rows.length;
    rows[next].focus();
    ev.preventDefault();
  });

  function engineEl(res) {
    return h('span', {
      class: 'nav-engine ' + (res.lsp ? 'lsp' : 'text'),
      title: res.lsp
        ? `Answered by the language server (${res.engine}), from the files on disk — which here are the files of this revision`
        : 'A whole-word text search of the files at this revision. It knows nothing of scopes or types: "definitions" are lines matching a pattern such as "fn name" or "def name".',
    }, res.engine);
  }

  function snippetEl(text, name) {
    return h('code', { class: 'nav-code' }, markParts(text, name).map((p) => (p.mark ? h('mark', {}, p.text) : p.text)));
  }

  const keyOf = (item) => `${item.external ? 'x' : 'r'}\n${item.path}\n${item.line}`;

  function listEl(res, { tagDefs }) {
    const here = current.where;
    const out = [];
    for (const group of groupByFile(res.items)) {
      out.push(h('div', { class: 'nav-file', title: group.path },
        h('bdi', {}, shortPath(group.path, 90)),
        group.external ? h('span', { class: 'tag dim', title: 'This file is not part of the revision shown (the standard library, a dependency, build output). diffview does not serve files from outside the repository.' }, 'outside this revision — not shown') : null));
      for (const item of group.items) {
        if (group.external) {
          out.push(h('div', { class: 'nav-row external' }, h('span', { class: 'nav-ln' }, String(item.line)), h('span', { class: 'nav-ext' }, `line ${item.line}`)));
          continue;
        }
        const isHere = item.path === here.path && item.line === here.line;
        const row = h('button', { type: 'button', class: 'nav-row' + (keyOf(item) === current.picked ? ' picked' : ''), dataset: { key: keyOf(item) } },
          h('span', { class: 'nav-ln' }, String(item.line)),
          snippetEl(item.text, res.name),
          tagDefs && item.def ? h('span', { class: 'tag', title: 'This line matches a definition pattern for its language — a guess, not a fact' }, 'likely definition') : null,
          item.weak ? h('span', { class: 'tag dim', title: 'A field, a member of a grouped declaration, a local binding or a constructor: a definition only in some contexts, so listed after the clearer ones' }, 'member or local') : null,
          isHere ? h('span', { class: 'tag dim', title: 'The line you looked the name up from' }, 'here') : null);
        row.addEventListener('click', () => pick(item));
        out.push(row);
      }
    }
    return out;
  }

  function section(title, res, error, { empty, tagDefs = false, body: content = null }) {
    const head = h('div', { class: 'nav-sec-head' }, h('span', { class: 'nav-sec-title' }, title));
    const kids = [head];
    if (error) {
      kids.push(h('div', { class: 'nav-msg error' }, error));
    } else if (!res) {
      kids.push(h('div', { class: 'nav-msg' }, 'Looking…'));
    } else {
      if (!content && res.items.length) head.append(h('span', { class: 'count' }, res.truncated ? `${res.items.length}+` : String(res.items.length)));
      head.append(engineEl(res));
      if (res.note) head.append(h('span', { class: 'nav-note', title: res.note }, res.note));
      if (content) kids.push(content);
      else if (res.items.length === 0) kids.push(h('div', { class: 'nav-msg' }, empty));
      else kids.push(...listEl(res, { tagDefs }));
      if (res.truncated) kids.push(h('div', { class: 'nav-msg' }, 'There is more than is shown here: the search stopped at its limit.'));
    }
    return h('section', { class: 'nav-sec' }, kids);
  }

  function render() {
    const c = current;
    if (!c) return;
    nameEl.textContent = c.where.name;
    // Only where asking again can help: a server still starting or slow
    // (the server marks those notes `retry`), a request that failed. Not
    // for "not the one on disk" or "found nothing".
    againBtn.hidden = !((c.def && c.def.retry) || (c.refs && c.refs.retry) || c.errors.def || c.errors.refs);
    const kids = [];
    if (c.hover && c.hover.hover) {
      kids.push(section('What it is', c.hover, null, { body: h('pre', { class: 'nav-hover' }, c.hover.hover) }));
    }
    const plural = c.def && c.def.items.length !== 1 ? 's' : '';
    kids.push(section(c.def && !c.def.lsp ? `Likely definition${plural}` : `Definition${plural}`, c.def, c.errors.def, {
      empty: c.def && c.def.lsp ? 'No definition.' : 'No line looks like a definition of this name (by the patterns for its language). See the occurrences below.',
    }));
    kids.push(section(c.refs && !c.refs.lsp ? 'All occurrences' : 'References', c.refs, c.errors.refs, {
      empty: 'None found.',
      tagDefs: Boolean(c.refs && !c.refs.lsp),
    }));
    // Keep the reader's place in the list across the three answers.
    const top = body.scrollTop;
    const focused = document.activeElement && body.contains(document.activeElement) ? document.activeElement.dataset.key : null;
    body.replaceChildren(...kids);
    body.scrollTop = top;
    if (focused) [...body.querySelectorAll('button.nav-row')].find((b) => b.dataset.key === focused)?.focus();
  }

  async function pick(item) {
    if (!current) return;
    current.picked = keyOf(item);
    for (const row of body.querySelectorAll('button.nav-row')) row.classList.toggle('picked', row.dataset.key === current.picked);
    await goTo({ rev: current.where.rev, path: item.path, line: item.line });
  }

  // run asks the three questions about one place and fills the panel as
  // the answers come; a single definition elsewhere is gone to at once.
  async function run(where) {
    const mine = ++seq;
    disarm();
    peeks.clear(); // a server may be running after this: ask afresh
    current = { where, def: null, refs: null, hover: null, errors: {}, picked: null };
    panel.hidden = false;
    body.scrollTop = 0;
    render();
    const settle = (slot) => [
      (res) => {
        if (mine !== seq) return;
        current[slot] = res;
        render();
      },
      (err) => {
        if (mine !== seq) return;
        if (slot !== 'hover') current.errors[slot] = err.message;
        render();
      },
    ];
    const def = api.navDefinition(where);
    def.then(...settle('def'));
    api.navReferences(where).then(...settle('refs'));
    api.navHover(where).then(...settle('hover'));
    let res;
    try {
      res = await def;
    } catch {
      return;
    }
    if (mine !== seq) return;
    const target = jumpTarget(res.items, where);
    if (target) await pick(target);
  }

  function lookup(w) {
    const where = whereOf(w);
    if (!where) {
      toast('This line has no revision to look the name up in');
      return;
    }
    run(where);
  }

  // act is the keyboard path (`d`): the selected name, else the one under
  // the pointer, else the one at the caret a click left.
  function act() {
    if (!enabled()) return;
    const sel = window.getSelection();
    let w = sel && !sel.isCollapsed ? wordInSelection() : null;
    if (!w && pointer) w = wordAtPoint(pointer.x, pointer.y);
    if (!w) w = wordInSelection();
    if (!w) {
      toast('Select a name, or point at one, and press d — or Ctrl/Cmd+click it — to go to its definition');
      return;
    }
    lookup(w);
  }

  return {
    act,
    close,
    isOpen: () => !panel.hidden,
    // closePopover hides the Ctrl-hover popover; true if there was one.
    closePopover() {
      const was = !pop.hidden;
      disarm();
      return was;
    },
  };
}
