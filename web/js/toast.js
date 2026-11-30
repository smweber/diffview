// Small transient UI: a toast along the bottom (optionally with one action,
// e.g. Undo), the app's own confirm / message dialog, and copying text to
// the clipboard with a dialog to fall back on.
import { h } from './dom.js';

let toastEl = null;
let toastTimer = null;

// toast shows a short message for a few seconds. With `action` (a label)
// it carries a button; onAction runs if that is clicked before it fades.
export function toast(message, { action = null, onAction = () => {}, ms = 3500 } = {}) {
  if (!toastEl) {
    toastEl = h('div', { class: 'toast', role: 'status', hidden: true });
    document.body.append(toastEl);
  }
  const hide = () => {
    toastEl.hidden = true;
  };
  const parts = [h('span', {}, message)];
  if (action) {
    const btn = h('button', { type: 'button', class: 'toast-action' }, action);
    btn.addEventListener('click', () => {
      clearTimeout(toastTimer);
      hide();
      onAction();
    });
    parts.push(btn);
  }
  toastEl.replaceChildren(...parts);
  toastEl.hidden = false;
  clearTimeout(toastTimer);
  toastTimer = setTimeout(hide, ms);
}

// modal shows a small dialog over the page and resolves with the value of
// the button that closed it (`cancelValue` for Esc or a click outside).
// Enter presses the default button; Tab stays inside the dialog; the page's
// own shortcuts do not see the keys. Focus returns to where it was.
function modal({ title, message, body = null, buttons, cancelValue, wide = false, hint = '' }) {
  return new Promise((resolve) => {
    const returnFocus = document.activeElement;
    const els = buttons.map((b) => {
      const el = h('button', { type: 'button', class: [b.primary ? 'primary' : '', b.danger ? 'danger' : ''].join(' ').trim() || null }, b.label);
      el.addEventListener('click', () => finish(b.value));
      return el;
    });
    const fallbackFocus = els[Math.max(0, buttons.findIndex((b) => b.primary))];
    const box = h('div', { class: 'dialog' + (wide ? ' wide' : ''), role: 'alertdialog', 'aria-modal': 'true', 'aria-label': title },
      h('h2', {}, title),
      message ? h('p', { class: 'dialog-text' }, message) : null,
      body,
      h('div', { class: 'dialog-foot' }, hint ? h('span', { class: 'dialog-hint' }, hint) : null, els));
    const overlay = h('div', { class: 'overlay dialog-overlay' }, box);
    function finish(value) {
      overlay.remove();
      if (returnFocus && returnFocus.focus && returnFocus.isConnected) returnFocus.focus();
      resolve(value);
    }
    overlay.addEventListener('mousedown', (ev) => {
      if (ev.target === overlay) finish(cancelValue);
    });
    overlay.addEventListener('keydown', (ev) => {
      ev.stopPropagation(); // not the page's shortcuts
      if (ev.key === 'Escape') {
        ev.preventDefault();
        finish(cancelValue);
      } else if (ev.key === 'Enter' && ev.target.tagName !== 'BUTTON' && ev.target.tagName !== 'TEXTAREA') {
        ev.preventDefault();
        fallbackFocus.click();
      } else if (ev.key === 'Tab') {
        // Keep the focus among the dialog's own controls.
        const stops = [...box.querySelectorAll('button, textarea')];
        const at = stops.indexOf(document.activeElement);
        ev.preventDefault();
        stops[(at + (ev.shiftKey ? -1 : 1) + stops.length) % stops.length].focus();
      }
    });
    document.body.append(overlay);
    (body && body.tagName === 'TEXTAREA' ? body : fallbackFocus).focus();
    if (body && body.select) {
      // Selected for copying, but shown from its beginning (selecting
      // leaves some browsers scrolled to the end).
      body.select();
      body.scrollTop = 0;
      if (typeof requestAnimationFrame === 'function') requestAnimationFrame(() => (body.scrollTop = 0));
    }
  });
}

// confirmDialog asks a yes/no question; resolves true on yes. (The native
// window.confirm blocks the whole page, events included, and looks foreign.)
//
// Which button Enter presses is deliberate. An ordinary question starts on
// its confirm button: Enter confirms. A destructive one (`danger`: text or
// comments are thrown away) starts on Cancel, so that a stray Enter keeps
// what there is; its confirm button is marked as dangerous and has to be
// clicked or tabbed to. The footer says which it is.
export function confirmDialog(title, message, { confirm = 'OK', cancel = 'Cancel', danger = false } = {}) {
  return modal({
    title,
    message,
    hint: danger ? 'Esc to cancel' : 'Enter to confirm · Esc to cancel',
    cancelValue: false,
    buttons: [{ label: cancel, value: false }, { label: confirm, value: true, primary: !danger, danger }],
  });
}

// alertDialog tells the reader something they must not miss.
export function alertDialog(title, message) {
  return modal({ title, message, cancelValue: true, buttons: [{ label: 'OK', value: true, primary: true }] });
}

// showText puts text in a dialog, selected, for the reader to copy by
// hand. With `action` (a label) there is a second button; resolves true if
// that was pressed, false if the dialog was just closed.
export function showText(title, text, note = '', { action = null } = {}) {
  const area = h('textarea', { class: 'copy-text', readonly: true, spellcheck: 'false', 'aria-label': title });
  area.value = text;
  const buttons = action
    ? [{ label: 'Close', value: false }, { label: action, value: true, primary: true }]
    : [{ label: 'Done', value: false, primary: true }];
  return modal({ title, message: note, body: area, buttons, cancelValue: false, wide: true });
}

// writeClipboard copies text; resolves true if the browser took it. The
// asynchronous clipboard exists only in a secure context (localhost counts)
// and may refuse: no permission, or the click that asked is too long ago.
export async function writeClipboard(text) {
  try {
    if (!navigator.clipboard || !window.isSecureContext) return false;
    await navigator.clipboard.writeText(text);
    return true;
  } catch {
    return false;
  }
}

// copyText copies to the clipboard; if the browser refuses, the text is
// shown to be copied by hand. Resolves true if it was copied.
export async function copyText(text, title = 'Copy the review') {
  if (await writeClipboard(text)) return true;
  await showText(title, text, 'The browser did not allow copying to the clipboard. The text is selected: copy it with Ctrl+C / ⌘C.');
  return false;
}
