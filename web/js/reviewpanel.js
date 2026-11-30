// The review drawer (#review, docked on the right): every open comment
// grouped by file, the overall comment, and the actions that hand the
// review over. The comments themselves live in comments.js.
import { excerpt, groupComments, lineLabel } from './anchor.js';
import { api } from './api.js';
import { h } from './dom.js';
import { firstLine } from './format.js';
import { withKey } from './help.js';
import { prefs } from './prefs.js';
import { alertDialog, confirmDialog, copyText, showText, toast, writeClipboard } from './toast.js';

const plural = (n, word) => `${n} ${word}${n === 1 ? '' : 's'}`;

// createReviewPanel wires up the drawer and the top bar's review button.
//   comments           the controller from comments.js
//   fileOrder()        paths of the diff on screen, in its order
//   onJump(entry)      a comment was clicked: {comment, placement}
//   onJumpDraft(draft) an unsaved draft that is not on screen was clicked
//   serverGone()       the server has stopped answering (main.js shows that)
export function createReviewPanel({ comments, fileOrder, onJump, onJumpDraft, serverGone = () => false }) {
  const root = document.getElementById('review');
  const toggleBtn = document.getElementById('review-toggle');
  const toggleLabel = toggleBtn.querySelector('.label');
  const waitNote = document.getElementById('wait-note');
  const countEl = document.getElementById('review-count');
  const totalEl = document.getElementById('review-total');
  const warningEl = document.getElementById('review-warning');
  const overallEl = document.getElementById('review-overall');
  const savedEl = document.getElementById('review-saved');
  const listEl = document.getElementById('review-list');
  const copyBtn = document.getElementById('review-copy');
  const finishBtn = document.getElementById('review-finish');
  const discardBtn = document.getElementById('review-discard');
  let open = prefs.get('review.open', '0') === '1';
  let finishedShown = false;

  function setOpen(next) {
    open = next;
    prefs.set('review.open', open ? '1' : '0');
    root.hidden = !open;
    toggleBtn.setAttribute('aria-pressed', String(open));
    if (open) render();
  }
  toggleBtn.addEventListener('click', () => setOpen(!open));
  document.getElementById('review-close').addEventListener('click', () => setOpen(false));

  overallEl.addEventListener('input', () => {
    comments.setOverall(overallEl.value);
    showSaved();
  });
  overallEl.addEventListener('blur', () => comments.flushOverall());
  overallEl.addEventListener('keydown', (ev) => {
    if (ev.key === 'Escape') overallEl.blur();
  });

  function showSaved() {
    if (!comments.review.body && comments.overallSaved) savedEl.textContent = '';
    else savedEl.textContent = comments.overallSaved ? 'saved' : 'saving…';
  }

  // item draws one comment of the list.
  function item(entry, { showChange = false } = {}) {
    const { comment: c, placement: p } = entry;
    const path = p.path || c.path;
    // path:N only for a line of the new file as it is; anything else is
    // said in words, as in the export.
    const range = c.endLine > c.line ? `${c.line}–${c.endLine}` : String(c.line);
    let where = `${path}:${lineLabel(c, p).replace(/^old /, '')}`;
    let note = '';
    if (c.kind === 'file') where = path;
    else if (p.status === 'outdated') [where, note] = [c.path, c.side === 'old' ? `was old line${c.endLine > c.line ? 's' : ''} ${range}` : `was line${c.endLine > c.line ? 's' : ''} ${range}`];
    else if (c.side === 'old') [where, note] = [path, `old ${lineLabel(c, p).replace(/^old /, '').includes('–') ? 'lines' : 'line'} ${lineLabel(c, p).replace(/^old /, '')}, deleted`];
    const tags = [];
    if (c.kind === 'file') tags.push(h('span', { class: 'tag' }, 'file'));
    if (note) tags.push(h('span', { class: 'rv-note-inline' }, note));
    if (p.status === 'moved') tags.push(h('span', { class: 'tag' }, p.path !== c.path ? `moved from ${c.path}:${range}` : `moved from ${range}`));
    if (p.status === 'outdated') tags.push(h('span', { class: 'tag warn' }, p.reason ? `outdated: ${p.reason.replace(/^the lines are /, '')}` : 'outdated'));
    if (showChange) {
      const newest = c.changes[0];
      const oldest = c.changes[c.changes.length - 1];
      const name = c.changes.length > 1 ? `${oldest.changeId.slice(0, 8)}..${newest.changeId.slice(0, 8)}` : newest.changeId.slice(0, 8);
      tags.push(h('span', { class: 'tag', title: c.changes.map((ch) => `${ch.changeId.slice(0, 8)}  ${ch.description || '(no description)'}`).join('\n') }, name));
    }
    const code = excerpt(c);
    const el = h('div', { class: 'rv-item', role: 'button', tabindex: '0', title: 'Go to this comment', dataset: { id: c.id } },
      // The box is right-to-left so a long path is cut at its left end and
      // the line number stays; <bdi> keeps the text itself left-to-right.
      h('div', { class: 'rv-line' }, h('span', { class: 'rv-where' }, h('bdi', {}, where)), tags),
      code ? h('div', { class: 'rv-code' }, code) : null,
      h('div', { class: 'rv-text' }, c.body));
    const go = () => onJump(entry);
    el.addEventListener('click', go);
    el.addEventListener('keydown', (ev) => {
      if (ev.key === 'Enter' || ev.key === ' ') {
        ev.preventDefault();
        go();
      }
    });
    return el;
  }

  function group(title, note, children) {
    return h('section', { class: 'rv-group' },
      h('h3', { class: 'rv-title', title: note || title }, title),
      note ? h('p', { class: 'rv-note' }, note) : null,
      children);
  }

  function draftItem(draft) {
    const where = draft.kind === 'edit' ? 'an edit' : draft.kind === 'file' ? draft.path : `${draft.path}:${draft.line}`;
    const drop = h('button', { type: 'button', class: 'close', title: 'Discard this draft', 'aria-label': 'Discard this draft' }, '×');
    drop.addEventListener('click', async (ev) => {
      ev.stopPropagation();
      if (await confirmDialog('Discard this draft?', 'Its text is not saved anywhere else.', { confirm: 'Discard', danger: true })) comments.discardDraft(draft.key);
    });
    const el = h('div', { class: 'rv-item rv-draft', role: 'button', tabindex: '0', title: 'Go to this draft' },
      h('div', { class: 'rv-line' }, h('span', { class: 'rv-where' }, h('bdi', {}, where)), h('span', { class: 'tag warn' }, 'unsaved'), drop),
      h('div', { class: 'rv-text' }, firstLine(draft.text)));
    el.addEventListener('click', () => {
      if (!comments.showDraft(draft.key)) onJumpDraft(draft);
    });
    return el;
  }

  function render() {
    const review = comments.review;
    const n = comments.comments.length;
    const drafts = comments.drafts();
    countEl.textContent = String(n);
    countEl.hidden = n === 0;
    toggleBtn.classList.toggle('has-comments', n > 0);
    toggleBtn.setAttribute('aria-label', `Review, ${plural(n, 'comment')}`);
    const wait = Boolean(review.wait);
    // With --wait somebody is blocked until this review is finished: the
    // top bar says so, and its button is the way to finish.
    // ...while that is still so: not once the review was sent, and not
    // when the server (and with it whoever waited) is gone.
    const over = Boolean(review.finished) || comments.gone;
    const waiting = wait && !over;
    toggleBtn.classList.toggle('primary', waiting);
    toggleLabel.textContent = waiting ? 'Finish review' : 'Review';
    waitNote.hidden = !waiting;
    toggleBtn.title = waiting
      ? withKey('An agent is waiting for this review (diffview --wait). Open the review to check it and send it', 'review')
      : withKey('Show or hide the review: all comments, and sending them', 'review');
    finishBtn.textContent = wait ? 'Finish review' : 'Copy & finish';
    finishBtn.title = wait
      ? 'Send the review to the program that is waiting for it (diffview --wait); diffview then exits'
      : 'Copy the review, then archive the comments so the next review starts empty';
    const nothing = n === 0 && !review.body;
    discardBtn.disabled = (nothing && drafts.length === 0) || over;
    copyBtn.disabled = over;
    finishBtn.disabled = over || (nothing && !wait);
    overallEl.disabled = over;
    if (review.finished && !finishedShown) showFinished();
    if (!open) return;

    totalEl.textContent = n ? plural(n, 'comment') : '';
    warningEl.hidden = !review.warning;
    warningEl.textContent = review.warning || '';
    if (document.activeElement !== overallEl && overallEl.value !== review.body) overallEl.value = review.body || '';
    showSaved();

    const groups = groupComments(comments.entries(), fileOrder());
    const parts = [];
    for (const file of groups.files) {
      parts.push(h('section', { class: 'rv-group' },
        h('h3', { class: 'rv-title rv-file', title: file.path }, h('bdi', {}, file.path)),
        file.entries.map((e) => item(e))));
    }
    if (groups.outdated.length) {
      parts.push(group('Outdated', 'The commented code has been edited or removed since.', groups.outdated.map((e) => item(e))));
    }
    if (groups.elsewhere.length) {
      parts.push(group('On other changes', 'Made in another selection; click one to go there.', groups.elsewhere.map((e) => item(e, { showChange: true }))));
    }
    if (drafts.length) parts.push(group('Unsaved drafts', 'Open editors with text that is not saved yet.', drafts.map(draftItem)));
    if (parts.length === 0) {
      parts.push(h('p', { class: 'rv-empty' },
        'No comments yet. Click a line number (or drag over several) to comment on code, use “Comment” in a file header for a whole file, or press ', h('kbd', {}, 'c'), ' on the line under the pointer.'));
    }
    listEl.replaceChildren(...parts);
  }

  async function copy() {
    try {
      if (!(await comments.flushOverall())) throw new Error('the overall comment could not be saved');
      const markdown = await api.exportReview();
      if (await copyText(markdown)) toast('Review copied to the clipboard');
    } catch (err) {
      if (!serverGone()) alertDialog('Could not export the review', err.message);
    }
  }

  // finish hands the review over. With --wait: to the waiting program,
  // after which diffview exits. Without: "Copy & finish" — copy it, then
  // archive it so the next review starts empty.
  async function finish() {
    const wait = Boolean(comments.review.wait);
    // A review must not go out without the overall comment just typed.
    if (!(await comments.flushOverall())) {
      if (!serverGone()) alertDialog('The review was not sent', 'The overall comment could not be saved.');
      return;
    }
    // What the reader confirms is what is sent: the server refuses if the
    // review holds other comments by then.
    const ids = comments.comments.map((c) => c.id);
    const drafts = comments.drafts().length;
    const draftNote = drafts ? ` ${plural(drafts, 'unsaved draft')} will not be included.` : '';
    // Is this page's list still the review? Asked now, before anything is
    // copied or confirmed: a tab that fell behind (the review was finished
    // or changed elsewhere) must not put a stale review on the clipboard
    // and then be told "not sent". The server checks again at the end.
    try {
      const now = (await api.comments()).comments.map((c) => c.id);
      if (now.length !== ids.length || now.some((id) => !ids.includes(id))) {
        await comments.reload();
        alertDialog('The review has changed', `It was finished or edited somewhere else since this page loaded it (it has ${plural(now.length, 'comment')} now). The list has been refreshed: check it and finish again. Nothing was copied or sent.`);
        return;
      }
    } catch (err) {
      if (!err.offline) alertDialog('Could not finish the review', err.message);
      return;
    }
    let markdown = null;
    if (!wait) {
      // The text is fetched before the question is asked: the clipboard
      // can only be written while the click on "Copy & finish" below is
      // fresh, so nothing may be awaited between that click and the copy
      // except the copy itself.
      try {
        markdown = await api.exportReview();
      } catch (err) {
        if (!err.offline) alertDialog('Could not export the review', err.message);
        return;
      }
    }
    const ok = wait
      ? await confirmDialog('Send the review?', `${plural(ids.length, 'comment')} will be sent to the agent that is waiting, and diffview will exit.${draftNote}`, { confirm: 'Finish review' })
      : await confirmDialog('Copy and finish the review?', `${plural(ids.length, 'comment')} will be copied to the clipboard and archived; the next review starts empty.${draftNote}`, { confirm: 'Copy & finish' });
    if (!ok) return;
    if (!wait && !(await writeClipboard(markdown))) {
      // Not copied, so nothing is archived yet: the reader copies by hand
      // and says when to go on.
      const go = await showText('Copy the review', markdown,
        'The browser did not allow copying to the clipboard. The text is selected: copy it with Ctrl+C / ⌘C, then archive the review — or close this to keep reviewing.',
        { action: 'I have copied it — archive the review' });
      if (!go) return;
    }
    try {
      // Without --wait nothing but the comments is passed, so that what is
      // archived is the very text that was just copied.
      await api.finishReview(wait && comments.context ? comments.context.changes : [], ids);
    } catch (err) {
      if (err.status === 409) {
        // Changed or already sent elsewhere: show what is there now.
        await comments.reload();
        alertDialog('The review was not sent', `${err.message}. The list has been refreshed: check it and finish again.`);
        return;
      }
      // A server that is gone has its own full-page notice (main.js).
      if (!err.offline) alertDialog('Could not finish the review', err.message);
      return;
    }
    if (wait) {
      comments.markFinished();
      return;
    }
    await comments.reload();
    toast('Review copied; comments archived');
  }

  async function discard() {
    const n = comments.comments.length;
    const drafts = comments.drafts().length;
    const what = [plural(n, 'comment')];
    if (comments.review.body) what.push('the overall comment');
    if (drafts) what.push(plural(drafts, 'unsaved draft'));
    const ok = await confirmDialog('Discard the whole review?',
      `${what.join(', ').replace(/, ([^,]*)$/, ' and $1')} will be removed. Saved comments are moved to .jj/diffview/reviews/ and can be found there${drafts ? '; unsaved drafts are deleted for good' : ''}.`,
      { confirm: 'Discard all', danger: true });
    if (!ok) return;
    try {
      await api.discardReview();
      comments.discardDrafts();
      await comments.reload();
      toast(`Discarded ${what.join(', ').replace(/, ([^,]*)$/, ' and $1')}${n ? ' (saved comments are kept in .jj/diffview/reviews/)' : ''}`, { ms: 6000 });
    } catch (err) {
      alertDialog('Could not discard the review', err.message);
    }
  }

  copyBtn.addEventListener('click', copy);
  finishBtn.addEventListener('click', finish);
  discardBtn.addEventListener('click', discard);

  // showFinished covers the page once a --wait review has been handed over:
  // the server behind it is gone, so nothing in it would work any more.
  function showFinished() {
    finishedShown = true;
    document.body.append(h('div', { class: 'overlay review-sent', role: 'alertdialog', 'aria-label': 'Review sent' },
      h('div', { class: 'review-sent-box' },
        h('h2', {}, 'Review sent — you can close this tab'),
        h('p', {}, 'diffview handed your review to the program that was waiting for it and has exited. The comments are archived under .jj/diffview/reviews/.'))));
  }

  root.hidden = !open;
  toggleBtn.setAttribute('aria-pressed', String(open));

  return {
    render,
    toggle: () => setOpen(!open),
    open: () => setOpen(true),
    isOpen: () => open,
  };
}
