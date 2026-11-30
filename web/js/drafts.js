// Pure bookkeeping for unsaved comment drafts, so that text being typed
// survives an accidental reload. No DOM or storage in here: the store is a
// plain object the caller loads from and saves to localStorage
// ("diffview.drafts"), keyed by repo root (two repos can share a port, and
// so a localStorage) and the draft's key.
//
// A draft is the comment as it would be posted (see anchor.js for the
// anchor fields) plus {key, text, ts}; kind is "line", "file", "edit" (of
// the saved comment `id`) or "review" (the overall comment).
//
// While a tab has a draft's editor focused it also writes {owner, seen}:
// its own id and the time, renewed every couple of seconds. Other tabs show
// that draft read-only for as long as the claim is fresh (heldBy), so two
// tabs never type into the same draft and overwrite each other.

export const MAX_DRAFTS = 50;

// draftKey identifies what a draft is a draft of. Two editors cannot be
// open for the same key.
export function draftKey(d) {
  switch (d.kind) {
    case 'review':
      return 'review';
    case 'edit':
      return `edit:${d.id}`;
    case 'file':
      return `file:${d.to}:${d.path}`;
    default:
      return `line:${d.from}..${d.to}:${d.side}:${d.line}-${d.endLine}:${d.path}`;
  }
}

const storeKey = (repo, key) => `${repo}\n${key}`;

// putDraft stores a draft (dropping it instead when its text is blank),
// mutating and returning the store. Beyond MAX_DRAFTS the oldest go.
export function putDraft(store, repo, draft, now = Date.now(), max = MAX_DRAFTS) {
  const key = storeKey(repo, draft.key);
  delete store[key];
  // A blank draft is kept only while a tab is in it (the claim must be
  // visible to the others even before the first character).
  if (String(draft.text || '').trim() === '' && !draft.owner) return store;
  store[key] = { ...draft, ts: now };
  const keys = Object.keys(store).sort((a, b) => (store[a].ts || 0) - (store[b].ts || 0));
  for (let i = 0; i < keys.length - max; i++) delete store[keys[i]];
  return store;
}

export function dropDraft(store, repo, key) {
  delete store[storeKey(repo, key)];
  return store;
}

// draftsFor returns the repo's drafts, oldest first. Entries that are not
// drafts (a damaged store) are skipped.
export function draftsFor(store, repo) {
  const prefix = repo + '\n';
  return Object.keys(store || {})
    .filter((k) => k.startsWith(prefix))
    .map((k) => store[k])
    .filter((d) => d && typeof d === 'object' && typeof d.key === 'string' && typeof d.text === 'string')
    .sort((a, b) => (a.ts || 0) - (b.ts || 0));
}

export const CLAIM_MS = 6000;

// heldBy returns the id of the tab that is editing a stored draft right
// now, if that is another tab than `me` and its claim is fresh; else null.
// A tab that closed or lost the focus stops renewing, and the claim lapses.
export function heldBy(stored, me, now = Date.now(), fresh = CLAIM_MS) {
  if (!stored || !stored.owner || stored.owner === me) return null;
  return now - (stored.seen || 0) < fresh ? stored.owner : null;
}
