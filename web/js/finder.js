// The fuzzy file finder overlay (`t`). Matching is in fuzzy.js.
import { h } from './dom.js';
import { createSearch } from './fuzzy.js';

const LIMIT = 50;
const DEBOUNCE = 50; // ms between the last keystroke and the search

// createFinder returns {open, close, isOpen}.
//   loadItems()   resolves to [{path, changed}] — changed is the file's
//                 FileInfo when it is part of the diff, else null
//   onPick(item)  the user chose a file
export function createFinder({ loadItems, onPick }) {
  const input = h('input', {
    type: 'text', class: 'finder-input', placeholder: 'Find a file…', spellcheck: 'false',
    autocomplete: 'off', 'aria-label': 'Find a file', role: 'combobox', 'aria-expanded': 'true', 'aria-controls': 'finder-list',
  });
  const list = h('div', { class: 'finder-list', id: 'finder-list', role: 'listbox' });
  const status = h('div', { class: 'finder-status' });
  const box = h('div', { class: 'finder', role: 'dialog', 'aria-label': 'Find a file' }, input, list, status);
  const overlay = h('div', { class: 'overlay', hidden: true }, box);
  document.body.append(overlay);

  let items = [];
  let search = createSearch([]);
  let timer = null;
  let results = [];
  let active = 0;
  let seq = 0;
  let returnFocus = null;

  overlay.addEventListener('mousedown', (ev) => {
    if (ev.target === overlay) close();
  });
  // A burst of keystrokes is one search, for the text as it then stands.
  input.addEventListener('input', () => {
    clearTimeout(timer);
    timer = setTimeout(update, DEBOUNCE);
  });
  input.addEventListener('keydown', (ev) => {
    if (ev.key === 'Escape') close();
    else if (ev.key === 'ArrowDown' || (ev.key === 'n' && ev.ctrlKey)) move(1);
    else if (ev.key === 'ArrowUp' || (ev.key === 'p' && ev.ctrlKey)) move(-1);
    else if (ev.key === 'Enter') {
      // Enter right after typing must act on what was typed.
      if (timer) update();
      pick(active);
    }
    else return;
    ev.preventDefault();
  });
  list.addEventListener('click', (ev) => {
    const row = ev.target.closest('.finder-row');
    if (row) pick(Number(row.dataset.index));
  });

  function move(by) {
    if (results.length === 0) return;
    setActive((active + by + results.length) % results.length);
  }

  function setActive(index) {
    active = index;
    list.querySelectorAll('.finder-row').forEach((row, i) => {
      row.setAttribute('aria-selected', String(i === active));
      if (i === active) row.scrollIntoView({ block: 'nearest' });
    });
  }

  function pick(index) {
    const hit = results[index];
    if (!hit) return;
    close();
    onPick(hit.item);
  }

  // pathEl renders a path with the matched characters emphasised.
  function pathEl(path, positions) {
    const marks = new Set(positions);
    const parts = [];
    let run = '';
    let marked = false;
    const flush = () => {
      if (run) parts.push(marked ? h('b', {}, run) : run);
      run = '';
    };
    for (let i = 0; i < path.length; i++) {
      if (marks.has(i) !== marked) {
        flush();
        marked = marks.has(i);
      }
      run += path[i];
    }
    flush();
    return h('span', { class: 'path' }, parts);
  }

  function update() {
    clearTimeout(timer);
    timer = null;
    results = search(input.value.trim(), LIMIT);
    list.replaceChildren(...results.map(({ item, positions }, i) =>
      h('div', { class: 'finder-row', role: 'option', dataset: { index: i } },
        item.changed ? h('span', { class: 'badge ' + item.changed.status }, item.changed.status) : h('span', { class: 'badge none' }),
        pathEl(item.path, positions))));
    setActive(0);
    if (results.length === 0) status.textContent = items.length ? 'No matching files.' : status.textContent;
    else status.textContent = results.length === LIMIT ? `First ${LIMIT} matches of ${items.length} files` : `${results.length} of ${items.length} files`;
  }

  async function open() {
    if (!overlay.hidden) return;
    returnFocus = document.activeElement;
    overlay.hidden = false;
    input.value = '';
    items = [];
    results = [];
    list.replaceChildren();
    status.textContent = 'Loading files…';
    input.focus();
    const mine = ++seq;
    try {
      const loaded = await loadItems();
      if (mine !== seq || overlay.hidden) return;
      items = loaded;
      search = createSearch(items);
      status.textContent = '';
      update();
    } catch (err) {
      if (mine === seq) status.textContent = err.message;
    }
  }

  function close() {
    if (overlay.hidden) return;
    seq++;
    clearTimeout(timer);
    timer = null;
    overlay.hidden = true;
    if (returnFocus && returnFocus.focus && returnFocus !== document.body) returnFocus.focus();
    returnFocus = null;
  }

  return { open, close, isOpen: () => !overlay.hidden };
}
