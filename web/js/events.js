// Live refresh: the server reports the repo's state — operation id and a
// working-copy fingerprint — over SSE (see internal/server/events.go).
// EventSource reconnects by itself; every (re)connect starts with a "hello"
// carrying the current state, so nothing is missed while disconnected.

// watchRepo calls onState({opId, wc}) for the current state and every later
// one. The stream is only held while the tab is visible: browsers allow six
// connections per host, so background tabs each keeping one would starve
// the tab in front. Coming back reconnects, and the hello says where the
// repo is now.
export function watchRepo(onState) {
  if (typeof EventSource === 'undefined') return;
  let source = null;
  const handle = (ev) => {
    try {
      const state = JSON.parse(ev.data);
      if (state && state.opId) onState({ opId: state.opId, wc: state.wc || '' });
    } catch {
      // not ours
    }
  };
  const open = () => {
    if (source || document.hidden) return;
    source = new EventSource('/api/events');
    source.addEventListener('hello', handle);
    source.addEventListener('change', handle);
  };
  const close = () => {
    if (source) source.close();
    source = null;
  };
  document.addEventListener('visibilitychange', () => (document.hidden ? close() : open()));
  open();
}
