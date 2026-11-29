// Pure logic of the "Immutable history" fold at the end of the change list.
// No DOM in here.
//
// The default list is what `jj log` shows: mutable work and the immutable
// changes right under it. Older immutable history is folded away; opening
// the fold asks /api/log for `immutable=<depth>` generations of it, a page
// at a time. `info` is that response's `immutable` object:
// {depth, available, more}.

export const PAGE = 50; // generations of immutable history per page

// immutableDepth is the `immutable` parameter to request: nothing while
// the fold is closed, and nothing for a revset the user typed — that is
// listed exactly as typed.
export function immutableDepth(revset, open, pages) {
  return revset === '' && open ? Math.max(1, pages) * PAGE : 0;
}

// foldRow describes the row to draw under the list, or null for none:
// {expanded, more}. There is a row only for the default list, and only if
// the repo has immutable history the default list leaves out. `more` says
// a further page can be asked for; not once the list has hit its row cap,
// where asking would only cut it off somewhere else.
export function foldRow(revset, info, open, truncated) {
  if (revset !== '' || !info || !info.available) return null;
  const expanded = Boolean(open) && info.depth > 0;
  return { expanded, more: expanded && Boolean(info.more) && !truncated };
}
