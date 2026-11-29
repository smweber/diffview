// The sidebar shell: show/hide, drag to resize, two collapsible panels with
// a draggable divider between them. What the panels contain is not its
// business (changes.js, treeview.js).
import { prefs } from './prefs.js';

const MIN_WIDTH = 180;
const DEFAULT_WIDTH = 320;

export function initSidebar() {
  const sidebar = document.getElementById('sidebar');
  const resizer = document.getElementById('sidebar-resizer');
  const toggle = document.getElementById('sidebar-toggle');
  const divider = document.getElementById('panel-divider');
  const panels = [...sidebar.querySelectorAll('.panel')];
  const top = panels[0];

  let width = Number(prefs.get('sidebar.width', DEFAULT_WIDTH)) || DEFAULT_WIDTH;
  let hidden = prefs.get('sidebar.collapsed', '0') === '1';
  let split = Number(prefs.get('sidebar.split', 45)) || 45; // top panel's share, percent

  // The sidebar never takes more than 70% of the window — 45% once the
  // window is narrow, where the diff needs the room more — and the stored
  // width comes back when the window grows again.
  const clampWidth = (w) => {
    const share = window.innerWidth < 700 ? 0.45 : 0.7;
    const most = Math.max(120, window.innerWidth * share);
    return Math.max(Math.min(MIN_WIDTH, most), Math.min(w, most));
  };

  function apply() {
    sidebar.hidden = hidden;
    resizer.hidden = hidden;
    sidebar.style.width = clampWidth(width) + 'px';
    toggle.setAttribute('aria-pressed', String(!hidden));
    top.style.flexBasis = split + '%';
    const collapsed = panels.filter((p) => p.classList.contains('collapsed'));
    // With a panel collapsed there is nothing to divide.
    divider.hidden = collapsed.length > 0;
    sidebar.classList.toggle('one-open', collapsed.length === 1);
  }

  function setHidden(next) {
    hidden = next;
    prefs.set('sidebar.collapsed', hidden ? '1' : '0');
    apply();
  }
  toggle.addEventListener('click', () => setHidden(!hidden));

  // drag wires a handle to pointer movement; move(ev) updates, done() saves.
  function drag(handle, move, done) {
    handle.addEventListener('pointerdown', (ev) => {
      if (ev.button !== 0) return;
      ev.preventDefault();
      handle.setPointerCapture(ev.pointerId);
      handle.classList.add('dragging');
      document.body.classList.add('resizing');
      const stop = () => {
        handle.classList.remove('dragging');
        document.body.classList.remove('resizing');
        handle.removeEventListener('pointermove', move);
        handle.removeEventListener('pointerup', stop);
        handle.removeEventListener('pointercancel', stop);
        done();
      };
      handle.addEventListener('pointermove', move);
      handle.addEventListener('pointerup', stop);
      handle.addEventListener('pointercancel', stop);
    });
  }

  drag(
    resizer,
    (ev) => {
      width = clampWidth(ev.clientX - sidebar.getBoundingClientRect().left);
      sidebar.style.width = width + 'px';
    },
    () => prefs.set('sidebar.width', String(Math.round(width))),
  );
  resizer.addEventListener('dblclick', () => {
    width = DEFAULT_WIDTH;
    prefs.set('sidebar.width', String(width));
    apply();
  });

  drag(
    divider,
    (ev) => {
      const box = sidebar.getBoundingClientRect();
      if (box.height <= 0) return;
      split = Math.max(15, Math.min(85, ((ev.clientY - box.top) / box.height) * 100));
      top.style.flexBasis = split + '%';
    },
    () => prefs.set('sidebar.split', String(Math.round(split))),
  );

  for (const panel of panels) {
    const key = `panel.${panel.dataset.panel}.collapsed`;
    const button = panel.querySelector('.panel-toggle');
    const set = (collapsed) => {
      panel.classList.toggle('collapsed', collapsed);
      button.setAttribute('aria-expanded', String(!collapsed));
    };
    set(prefs.get(key, '0') === '1');
    button.addEventListener('click', () => {
      const collapsed = !panel.classList.contains('collapsed');
      set(collapsed);
      prefs.set(key, collapsed ? '1' : '0');
      apply();
    });
  }

  window.addEventListener('resize', apply);
  apply();
  return { toggle: () => setHidden(!hidden), isHidden: () => hidden };
}
