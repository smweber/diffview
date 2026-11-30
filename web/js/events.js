// Live refresh: the server reports the repo's state — operation id and a
// working-copy fingerprint — over SSE (see internal/server/events.go).
// EventSource reconnects by itself; every (re)connect starts with a "hello"
// carrying the current state, so nothing is missed while disconnected.

// watchRepo calls onState({opId, wc}) for the current state and every later
// one. The stream is only held while the tab is visible: browsers allow six
// connections per host, so background tabs each keeping one would starve
// the tab in front. Coming back reconnects, and the hello says where the
// repo is now.
//
// onComments({finished}) is called when the review changed on the server
// (a comment saved in another tab), and on every (re)connect, since changes
// made while this tab was hidden were not heard.
//
// onLost() is called when the open stream breaks — the first sign that the
// server may have gone, seconds before any request of the reader's would
// find out. It is only a hint: the stream also breaks when the page is
// being left, and EventSource reconnects by itself; the callee asks the
// server before it says anything. Closing the stream ourselves (tab
// hidden, stop) is not a break.
//
// Returns {stop}: close the stream for good.
export function watchRepo(onState, onComments = () => {}, onLost = () => {}) {
  if (typeof EventSource === 'undefined') return { stop() {} };
  let source = null;
  let stopped = false;
  const handle = (ev) => {
    try {
      const state = JSON.parse(ev.data);
      if (state && state.opId) onState({ opId: state.opId, wc: state.wc || '' });
    } catch {
      // not ours
    }
  };
  const open = () => {
    if (source || document.hidden || stopped) return;
    const mine = new EventSource('/api/events');
    source = mine;
    mine.addEventListener('error', () => {
      if (source === mine && !document.hidden) onLost();
    });
    source.addEventListener('hello', handle);
    source.addEventListener('change', handle);
    source.addEventListener('hello', () => onComments({ finished: false }));
    source.addEventListener('comments', (ev) => {
      let note = {};
      try {
        note = JSON.parse(ev.data) || {};
      } catch {
        // an empty note still means "look again"
      }
      onComments({ finished: Boolean(note.finished) });
    });
  };
  const close = () => {
    if (source) source.close();
    source = null;
  };
  document.addEventListener('visibilitychange', () => (document.hidden ? close() : open()));
  open();
  return {
    stop() {
      stopped = true;
      close();
    },
  };
}
