// Pure helpers for comments in the page. No DOM, no network in here.
//
// Where a saved comment shows is NOT decided here: the server places every
// comment in the selection on screen (GET /api/comments?from=&to=, see
// internal/server/placement.go — it follows the commented lines through
// the diff between the commit commented on and the commit shown) and the
// page draws what it is told, so the page and the exported review cannot
// disagree. A placement is {status, path, side, line, endLine}:
//   exact      on the lines it was made on
//   moved      the change was rewritten; the same lines, elsewhere now
//   outdated   the lines were edited or removed: shown with its quote at
//              the top of the file, never on a line
//   elsewhere  made in another selection: listed in the review panel only
//   pending    (page only) the server has not answered for this selection
//
// What is decided here is only what must be instant and has no server
// copy: unsaved drafts. A draft made on the content on screen is exact; one
// that outlived a rewrite of its change (a reload after the author amended)
// is looked for by its quoted lines in the rows already loaded, and
// accepted only where those lines occur exactly once.

// The server stores at most this much of a quote (comments.MaxQuoteLines,
// MaxQuoteLine); longer ranges and lines are cut the same way on both ends.
export const MAX_QUOTE_LINES = 100;
export const MAX_QUOTE_LINE = 1000;

const ENTITIES = { amp: '&', lt: '<', gt: '>', quot: '"', apos: "'" };

// htmlText turns one of the server's highlighted lines back into its text:
// tags dropped, entities decoded. (Go's html.EscapeString writes &amp; &lt;
// &gt; &#34; &#39;.)
export function htmlText(html) {
  if (!html) return '';
  return String(html)
    .replace(/<[^>]*>/g, '')
    .replace(/&(#x[0-9a-fA-F]+|#\d+|[a-zA-Z]+);/g, (whole, name) => {
      if (name[0] !== '#') return ENTITIES[name] ?? whole;
      const code = name[1] === 'x' || name[1] === 'X' ? parseInt(name.slice(2), 16) : parseInt(name.slice(1), 10);
      try {
        return String.fromCodePoint(code);
      } catch {
        return whole;
      }
    });
}

// cutLine cuts a line to MAX_QUOTE_LINE characters (code points, as the
// server counts them); a line that was longer ends in "…" so the cut shows.
// comments.CutLine in Go does the same.
export function cutLine(line) {
  if (line.length <= MAX_QUOTE_LINE) return line;
  const chars = Array.from(line);
  if (chars.length <= MAX_QUOTE_LINE) return line;
  return chars.slice(0, MAX_QUOTE_LINE - 1).join('') + '…';
}

// makeQuote is what a comment on lines line..endLine (1-based, inclusive)
// of `lines` stores as its quote.
export function makeQuote(lines, line, endLine) {
  return lines.slice(line - 1, Math.min(endLine, line - 1 + MAX_QUOTE_LINES)).map(cutLine);
}

// locateUnique finds `quote` as a block of consecutive lines in `lines` and
// returns the 1-based line it starts at — only if it is there exactly once;
// otherwise 0. Text cannot tell two copies of "return err" apart, so
// several matches are "not found", never a guess. (comments.LocateUnique
// is the server's copy of the rule.)
export function locateUnique(lines, quote) {
  if (!quote || quote.length === 0 || quote.length > lines.length) return 0;
  let found = 0;
  for (let start = 0; start + quote.length <= lines.length; start++) {
    let match = true;
    for (let i = 0; i < quote.length && match; i++) match = cutLine(lines[start + i]) === quote[i];
    if (!match) continue;
    if (found) return 0;
    found = start + 1;
  }
  return found;
}

// selectionContext is what anchoring needs to know about the selection on
// screen, from an /api/diff response and its canonical refs ({from, to}).
export function selectionContext(diff, sel) {
  const oldest = diff.changes[diff.changes.length - 1];
  return {
    repo: diff.repo,
    from: sel.from,
    to: sel.to,
    fromCommit: diff.fromCommit,
    newCommit: diff.toCommit,
    oldCommit: [...(oldest.parents || [])].sort().join(','),
    changes: diff.changes.map((c) => ({
      changeId: c.changeId,
      commitId: c.commitId,
      description: String(c.description || '').split('\n')[0],
    })),
  };
}

// sideCommit is the commit a side's text comes from in a selection.
export function sideCommit(ctx, side) {
  return side === 'old' ? ctx.oldCommit : ctx.newCommit;
}

// placeDraft says where an unsaved draft shows in the selection. `lines`
// is the text of its side of its file as loaded in the page (an array), or
// null when that file's rows are not loaded.
// Returns {status, path, side, line, endLine}; status is exact, moved,
// pending (rows not loaded yet), elsewhere (another selection) or outdated
// (its lines are not there, or not exactly once).
export function placeDraft(draft, ctx, lines) {
  const base = { path: draft.path, side: draft.side || 'new', line: 0, endLine: 0 };
  const old = draft.side === 'old' && draft.kind !== 'file';
  // The new side's text is decided by the newest change alone; the old
  // side's deletions belong to the selection's oldest change.
  const sameEnd = old ? draft.from === ctx.from : draft.to === ctx.to;
  const sameCommit = draft.commit === sideCommit(ctx, old ? 'old' : 'new');
  if (old ? !sameEnd : !sameEnd && !sameCommit) return { ...base, status: 'elsewhere' };
  if (draft.kind === 'file') return { ...base, status: 'exact' };
  const at = { line: draft.line, endLine: draft.endLine };
  if (sameCommit) return { ...base, ...at, status: 'exact' };
  if (lines === null || lines === undefined) return { ...base, ...at, status: 'pending' };
  // A quote cut to its first lines cannot vouch for the whole range.
  if (draft.quote.length < draft.endLine - draft.line + 1) return { ...base, status: 'outdated' };
  const line = locateUnique(lines, draft.quote);
  if (!line) return { ...base, status: 'outdated' };
  return { ...base, status: 'moved', line, endLine: line + (draft.endLine - draft.line) };
}

// lineLabel names a comment's lines for people: "42", "42–45", "old 7".
export function lineLabel(comment, placement) {
  if (comment.kind === 'file') return 'file';
  const shown = placement && placement.line ? placement : comment;
  const range = shown.endLine > shown.line ? `${shown.line}–${shown.endLine}` : String(shown.line);
  return comment.side === 'old' ? `old ${range}` : range;
}

// excerpt is the one line of code shown beside a comment in the panel.
export function excerpt(comment) {
  const quote = comment.quote || [];
  const first = quote.find((l) => l.trim() !== '') ?? quote[0] ?? '';
  return first.trim();
}

function byLine(a, b) {
  const fileFirst = (b.comment.kind === 'file') - (a.comment.kind === 'file');
  if (fileFirst) return fileFirst;
  const la = a.placement.line || a.comment.line;
  const lb = b.placement.line || b.comment.line;
  if (la !== lb) return la - lb;
  if (a.comment.side !== b.comment.side) return a.comment.side === 'old' ? -1 : 1;
  return String(a.comment.created).localeCompare(String(b.comment.created));
}

// groupComments arranges the review for the panel. `entries` are
// {comment, placement}; `fileOrder` the paths of the diff on screen, in its
// order. Returns
//   files      [{path, entries}] — comments showing in this selection, files
//              in diff order (others after, by path), entries by line
//   outdated   entries whose code has changed, by path then old line
//   elsewhere  entries belonging to other selections, by path then line
export function groupComments(entries, fileOrder = []) {
  const rank = new Map(fileOrder.map((p, i) => [p, i]));
  const byPath = (a, b) => {
    const ra = rank.has(a) ? rank.get(a) : Infinity;
    const rb = rank.has(b) ? rank.get(b) : Infinity;
    if (ra !== rb) return ra - rb;
    return a < b ? -1 : a > b ? 1 : 0;
  };
  // The path a comment shows under: its placement's (a renamed file).
  const pathOf = (e) => e.placement.path || e.comment.path;
  const sorted = (list) => [...list].sort((a, b) => byPath(pathOf(a), pathOf(b)) || byLine(a, b));
  const files = [];
  for (const entry of sorted(entries.filter((e) => !['outdated', 'elsewhere'].includes(e.placement.status)))) {
    const last = files[files.length - 1];
    if (last && last.path === pathOf(entry)) last.entries.push(entry);
    else files.push({ path: pathOf(entry), entries: [entry] });
  }
  return {
    files,
    outdated: sorted(entries.filter((e) => e.placement.status === 'outdated')),
    elsewhere: sorted(entries.filter((e) => e.placement.status === 'elsewhere')),
  };
}
