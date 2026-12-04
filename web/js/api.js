// Thin fetch wrappers for the JSON API. Errors carry the server's message
// and, in `status`, the HTTP status (404 = the revision or path is gone).

// serverEvents are two things any request can find out, whoever made it:
//   gone()      the server did not answer at all — diffview has exited
//   finished()  it answered 409 "this review has been sent" (--wait)
// main.js sets them; a tab that was hidden when the review was sent holds
// no event stream and learns it this way.
export const serverEvents = { gone: () => {}, finished: () => {} };

// A page that is being left has its requests cancelled by the browser;
// those rejections say nothing about the server.
let leaving = false;
if (typeof window !== 'undefined' && window.addEventListener) {
  window.addEventListener('pagehide', () => {
    leaving = true;
  });
  window.addEventListener('pageshow', () => {
    leaving = false;
  });
  window.addEventListener('beforeunload', () => {
    leaving = true;
    // The navigation may yet not happen (a download, a cancelled prompt).
    setTimeout(() => {
      leaving = false;
    }, 4000);
  });
}

// probe asks the server one cheap question with a short deadline, to tell
// "this request failed" from "nobody is there". Resolves true if anything
// at all came back — any HTTP status is an answer. Probes are shared: many
// requests failing at once ask once.
let probing = null;
function probe() {
  if (!probing) {
    const stop = new AbortController();
    const timer = setTimeout(() => stop.abort(), 3000);
    probing = fetch('/api/review', { signal: stop.signal }).then(() => true, () => false).finally(() => {
      clearTimeout(timer);
      setTimeout(() => {
        probing = null;
      }, 0);
    });
  }
  return probing;
}

// checkServer is for hints that the server may have gone (the event stream
// broke): after a moment — a page being left says so meanwhile — it asks
// the server, and only if nothing answers is it reported gone. Resolves
// true when the server is there (or the page is on its way out).
export async function checkServer(delay = 500) {
  await new Promise((resolve) => setTimeout(resolve, delay));
  if (leaving) return true;
  const alive = await probe();
  if (!alive && !leaving) serverEvents.gone();
  return alive || leaving;
}

async function request(method, path, params = {}, body = undefined, as = 'json') {
  const query = new URLSearchParams();
  for (const [key, value] of Object.entries(params)) {
    if (value !== undefined && value !== null && value !== '') query.set(key, value);
  }
  const qs = query.toString();
  const init = { method };
  if (body !== undefined) {
    // The comment routes insist on this type: it is what keeps a form on
    // another site from posting to them (see readJSON in the server).
    init.headers = { 'Content-Type': 'application/json' };
    init.body = JSON.stringify(body);
  }
  let res;
  try {
    res = await fetch(path + (qs ? '?' + qs : ''), init);
  } catch (cause) {
    // No HTTP answer at all. (A slow jj behind the request is not this: a
    // 504 is an answer.) That is "the server is gone" only if the page is
    // not on its way out, the request was not cancelled by the page
    // itself, and a second, cheap request gets no answer either.
    const cancelled = leaving || (cause && cause.name === 'AbortError');
    const alive = cancelled || (await probe());
    if (!alive && !leaving) serverEvents.gone();
    const err = new Error(alive ? `${method} ${path} did not get through; try again` : 'diffview is not running (the server did not answer)');
    err.offline = !alive;
    err.cancelled = cancelled;
    throw err;
  }
  let data = null;
  try {
    data = as === 'text' && res.ok ? await res.text() : await res.json();
  } catch {
    // fall through to the status check
  }
  if (res.status === 409 && data && data.finished) serverEvents.finished();
  if (!res.ok || data === null) {
    const err = new Error((data && data.error) || `${method} ${path}: HTTP ${res.status}`);
    err.status = res.status;
    throw err;
  }
  return data;
}

export const api = {
  // {root, path, name, quit}: the repository, and whether quit() is allowed.
  info: () => request('GET', '/api/info'),
  quit: () => request('POST', '/api/quit', {}, {}),
  refresh: () => request('POST', '/api/refresh', {}, {}),
  log: (revset, limit, immutable) => request('GET', '/api/log', { revset, limit, immutable: immutable || undefined }),
  diff: (from, to) => request('GET', '/api/diff', { from, to }),
  diffFile: (from, to, path) => request('GET', '/api/diff/file', { from, to, path }),
  file: (rev, path) => request('GET', '/api/file', { rev, path }),
  tree: (rev) => request('GET', '/api/tree', { rev }),

  // Symbol navigation. where = {rev, path, line, col, name, passive?}: a
  // name at a place in a file at a commit (col: its index in the line).
  // Each answers {name, engine, lsp, note?, hover?, items, truncated?}.
  navDefinition: (where) => request('POST', '/api/nav/definition', {}, where),
  navReferences: (where) => request('POST', '/api/nav/references', {}, where),
  navHover: (where) => request('POST', '/api/nav/hover', {}, where),

  // The review: comments, the overall comment, and handing it over.
  // With a selection ({from, to, fromCommit, toCommit}) each comment comes
  // with its `placement` in it.
  comments: (selection = {}) => request('GET', '/api/comments', selection),
  addComment: (comment) => request('POST', '/api/comments', {}, comment),
  editComment: (id, body) => request('PUT', '/api/comments/' + encodeURIComponent(id), {}, { body }),
  deleteComment: (id) => request('DELETE', '/api/comments/' + encodeURIComponent(id), {}, {}),
  // Undo of a delete made a moment ago: the same comment comes back.
  restoreComment: (id) => request('POST', '/api/comments/' + encodeURIComponent(id) + '/restore', {}, {}),
  review: () => request('GET', '/api/review'),
  setReview: (body) => request('PUT', '/api/review', {}, { body }),
  exportReview: () => request('GET', '/api/review/export', {}, undefined, 'text'),
  finishReview: (changes, ids) => request('POST', '/api/review/finish', {}, { changes, ids }),
  discardReview: () => request('POST', '/api/review/discard', {}, {}),
};
