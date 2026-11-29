// Pure bookkeeping for "viewed" marks. No DOM or storage in here: the store
// is a plain object {key: sig} that the caller loads from and saves to
// localStorage.
//
// A mark belongs to one file of one selection of one repo and remembers the
// `sig` the file's diff had when the reader saw it (see /api/diff). When the
// diff changes, the sig no longer matches and the file counts as not viewed
// again. The repo root is part of the key because two repos can end up on
// the same port, and so in the same localStorage.

export const MAX_MARKS = 4000;

export function viewedKey(repo, selection, path) {
  return `${repo}\n${selection.from}..${selection.to}\n${path}`;
}

export function isViewed(store, repo, selection, path, sig) {
  return Boolean(sig) && store[viewedKey(repo, selection, path)] === sig;
}

// viewedState tells a file that was never marked ("none") from one whose
// mark still holds ("viewed") and one that was marked but whose diff has
// changed since ("changed") — the last is worth pointing out to the reader.
export function viewedState(store, repo, selection, path, sig) {
  const seen = store[viewedKey(repo, selection, path)];
  if (!seen || !sig) return 'none';
  return seen === sig ? 'viewed' : 'changed';
}

// setViewed marks or unmarks a file, mutating and returning the store. The
// oldest marks are dropped beyond MAX_MARKS (object keys keep insertion
// order; re-marking moves a key to the end).
export function setViewed(store, repo, selection, path, sig, viewed, max = MAX_MARKS) {
  const key = viewedKey(repo, selection, path);
  delete store[key];
  if (viewed && sig) store[key] = sig;
  const keys = Object.keys(store);
  for (let i = 0; i < keys.length - max; i++) delete store[keys[i]];
  return store;
}
