// Pure fuzzy matching for the file finder. No DOM in here.
//
// Two implementations of one scoring rule: fuzzyScore, which is allocation
// free and runs over every candidate on every keystroke, and fuzzyMatch,
// which also reports the matched positions and is only run for the few
// results that get drawn. A test holds them to the same scores.

const BOUNDARY = 8; // match right after a separator, or at the very start
const CAMEL = 6; // match on a lower->Upper step
const CONSECUTIVE = 10; // match directly after the previous match
const IN_NAME = 2; // match inside the file name rather than its directories
const NONE = -Infinity;

const SLASH = 47;
const isSeparatorCode = (c) => c === SLASH || c === 46 || c === 95 || c === 45 || c === 32; // / . _ - space

// bonusAt scores position j of `text` (`lower` is text.toLowerCase()).
function bonusAt(text, lower, j, nameStart) {
  let b = 1;
  if (j === 0 || isSeparatorCode(text.charCodeAt(j - 1))) b += BOUNDARY;
  else if (text.charCodeAt(j - 1) === lower.charCodeAt(j - 1) && text.charCodeAt(j) !== lower.charCodeAt(j)) b += CAMEL;
  if (j >= nameStart) b += IN_NAME;
  return b;
}

// Scratch rows for fuzzyScore, grown as needed and reused across calls.
let rows = { size: 0 };
function scratch(n, m) {
  if (rows.size < n) {
    const size = Math.max(256, n * 2);
    rows = {
      size,
      prevMatch: new Float64Array(size),
      prevBest: new Float64Array(size),
      curMatch: new Float64Array(size),
      curBest: new Float64Array(size),
      first: rows.first,
    };
  }
  if (!rows.first || rows.first.length < m) rows.first = new Int32Array(Math.max(64, m * 2));
  return rows;
}

// fuzzyScore scores `text` against the lower-cased query `q`: every query
// character must appear in order (ignoring case). Returns a number —
// higher is better — or -Infinity for no match. Runs of adjacent
// characters, starts of path segments and words, and the file name are
// preferred; shorter texts win ties. Pass `lower` when it is already known.
export function fuzzyScore(q, text, lower = text.toLowerCase()) {
  const m = q.length;
  const n = lower.length;
  if (m === 0) return 0;
  if (m > n) return NONE;
  const r = scratch(n, m);
  // Earliest possible position of each query character; also the cheap
  // rejection, done before any scoring.
  const first = r.first;
  for (let i = 0, j = 0; i < m; i++, j++) {
    j = lower.indexOf(q[i], j);
    if (j < 0) return NONE;
    first[i] = j;
  }
  const nameStart = text.lastIndexOf('/') + 1;
  let { prevMatch, prevBest, curMatch, curBest } = r;
  for (let i = 0; i < m; i++) {
    const qc = q.charCodeAt(i);
    const start = first[i];
    // Nothing of this row exists left of `start`, and the next row starts
    // further right still, so cells before `start` are never read.
    let best = NONE;
    for (let j = start; j < n; j++) {
      let match = NONE;
      if (lower.charCodeAt(j) === qc) {
        if (i === 0) {
          match = bonusAt(text, lower, j, nameStart);
        } else if (j > 0) {
          const adjacent = prevMatch[j - 1] + CONSECUTIVE;
          const apart = prevBest[j - 1];
          const from = adjacent >= apart ? adjacent : apart;
          if (from > NONE) match = bonusAt(text, lower, j, nameStart) + from;
        }
      }
      curMatch[j] = match;
      if (match > best) best = match;
      curBest[j] = best;
    }
    [prevMatch, curMatch] = [curMatch, prevMatch];
    [prevBest, curBest] = [curBest, prevBest];
  }
  const total = prevBest[n - 1];
  return total === NONE ? NONE : total - n * 0.01;
}

// fuzzyMatch is fuzzyScore plus the matched positions: {score, positions}
// or null.
export function fuzzyMatch(query, text) {
  const q = query.toLowerCase();
  const t = text.toLowerCase();
  const m = q.length;
  const n = t.length;
  if (m === 0) return { score: 0, positions: [] };
  if (m > n) return null;
  for (let i = 0, j = 0; i < m; i++, j++) {
    j = t.indexOf(q[i], j);
    if (j < 0) return null;
  }
  const nameStart = text.lastIndexOf('/') + 1;
  // match[i][j]: best score with q[i] matched at t[j].
  // best[i][j]: best score with q[0..i] matched somewhere in t[0..j];
  // bestAt[i][j] is where q[i] sits in that solution.
  const match = [];
  const best = [];
  const bestAt = [];
  const run = []; // run[i][j]: match[i][j] continues a run from (i-1, j-1)
  for (let i = 0; i < m; i++) {
    match.push(new Array(n).fill(NONE));
    best.push(new Array(n).fill(NONE));
    bestAt.push(new Array(n).fill(-1));
    run.push(new Array(n).fill(false));
    for (let j = i; j < n; j++) {
      if (t[j] === q[i]) {
        if (i === 0) {
          match[i][j] = bonusAt(text, t, j, nameStart);
        } else {
          const adjacent = match[i - 1][j - 1] + CONSECUTIVE;
          const apart = best[i - 1][j - 1];
          if (adjacent > NONE || apart > NONE) {
            run[i][j] = adjacent >= apart;
            match[i][j] = bonusAt(text, t, j, nameStart) + Math.max(adjacent, apart);
          }
        }
      }
      const before = j > 0 ? best[i][j - 1] : NONE;
      if (match[i][j] > before) {
        best[i][j] = match[i][j];
        bestAt[i][j] = j;
      } else {
        best[i][j] = before;
        bestAt[i][j] = j > 0 ? bestAt[i][j - 1] : -1;
      }
    }
  }
  const total = best[m - 1][n - 1];
  if (total === NONE) return null;
  const positions = new Array(m);
  let j = bestAt[m - 1][n - 1];
  for (let i = m - 1; i >= 0; i--) {
    positions[i] = j;
    if (i > 0) j = run[i][j] ? j - 1 : bestAt[i - 1][j - 1];
  }
  return { score: total - n * 0.01, positions };
}

// createSearch prepares finder items ({path, changed}) for repeated
// queries and returns search(query, limit) -> [{item, score, positions}],
// best first: changed files, then higher scores, then path order. An empty
// query keeps everything in that order.
//
// It is built for a keystroke at a time over a large list: paths are
// lower-cased once, only the `limit` best are kept (no full sort), and a
// query that extends the previous one only looks at what that one matched.
export function createSearch(items) {
  const lower = items.map((item) => item.path.toLowerCase());
  let lastQuery = null;
  let lastMatched = null; // indexes into items

  // before(a, b): entry a ranks ahead of entry b.
  const before = (a, b) => {
    if (a.changed !== b.changed) return a.changed;
    if (a.score !== b.score) return a.score > b.score;
    return a.item.path < b.item.path;
  };

  return function search(query, limit = 50) {
    const q = query.toLowerCase();
    const narrowing = lastQuery !== null && q.length > lastQuery.length && q.startsWith(lastQuery);
    const pool = narrowing ? lastMatched : null;
    const count = pool ? pool.length : items.length;
    const matched = [];
    const top = [];
    for (let k = 0; k < count; k++) {
      const index = pool ? pool[k] : k;
      const item = items[index];
      const score = fuzzyScore(q, item.path, lower[index]);
      if (score === NONE) continue;
      matched.push(index);
      const entry = { item, score, changed: Boolean(item.changed) };
      if (top.length === limit && !before(entry, top[limit - 1])) continue;
      let at = top.length;
      while (at > 0 && before(entry, top[at - 1])) at--;
      top.splice(at, 0, entry);
      if (top.length > limit) top.pop();
    }
    lastQuery = q;
    lastMatched = matched;
    return top.map(({ item, score }) => ({ item, score, positions: fuzzyMatch(query, item.path)?.positions ?? [] }));
  };
}

// rank is a one-off search.
export function rank(query, items, limit = 50) {
  return createSearch(items)(query, limit);
}
