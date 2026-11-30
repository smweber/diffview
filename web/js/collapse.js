// Pure helpers for laying out diff rows: which unchanged runs start hidden,
// how a hidden run shrinks when expanded, and how del/add rows pair up.
// Rows are referred to by index; ranges are {start, end} with end exclusive.

export const CONTEXT = 3; // unchanged lines kept visible around each change
export const MIN_GAP = 4; // never hide fewer lines than this behind a bar
export const STEP = 20; // lines revealed by one expand-up / expand-down

// initialGaps returns the hidden ranges for a file whose rows have the given
// types ("eq" | "add" | "del"). A file with no changes at all hides nothing.
export function initialGaps(types, context = CONTEXT, minGap = MIN_GAP) {
  const gaps = [];
  const total = types.length;
  if (!types.some((t) => t !== 'eq')) return gaps;
  let i = 0;
  while (i < total) {
    if (types[i] !== 'eq') {
      i++;
      continue;
    }
    let end = i;
    while (end < total && types[end] === 'eq') end++;
    // No context is owed towards the start or end of the file.
    const start = i === 0 ? 0 : i + context;
    const stop = end === total ? total : end - context;
    if (stop - start >= minGap) gaps.push({ start, end: stop });
    i = end;
  }
  return gaps;
}

// expandGap reveals part of a gap. dir is "down" (more lines after the code
// above the gap), "up" (more lines before the code below it) or "all".
// Returns the revealed range and what is left of the gap (null when nothing).
export function expandGap(gap, dir, step = STEP) {
  const size = gap.end - gap.start;
  if (dir === 'all' || size <= step) {
    return { reveal: { start: gap.start, end: gap.end }, rest: null };
  }
  if (dir === 'down') {
    return {
      reveal: { start: gap.start, end: gap.start + step },
      rest: { start: gap.start + step, end: gap.end },
    };
  }
  return {
    reveal: { start: gap.end - step, end: gap.end },
    rest: { start: gap.start, end: gap.end - step },
  };
}

// segments splits rows [0, total) into visible runs and gaps, in order.
// gaps must be sorted and non-overlapping. Gap segments keep a reference to
// the original gap object in `gap`.
export function segments(total, gaps) {
  const out = [];
  let at = 0;
  for (const gap of gaps) {
    if (gap.start > at) out.push({ start: at, end: gap.start });
    out.push({ start: gap.start, end: gap.end, gap });
    at = gap.end;
  }
  if (at < total) out.push({ start: at, end: total });
  return out;
}

// splitPairs lays rows [start, end) out for the side-by-side view. Each
// entry is {left, right} of row indexes (null for an empty side): an eq row
// sits on both sides, and a run of dels is zipped with the adds after it.
export function splitPairs(types, start = 0, end = types.length) {
  const out = [];
  let i = start;
  while (i < end) {
    if (types[i] === 'eq') {
      out.push({ left: i, right: i });
      i++;
      continue;
    }
    let dels = i;
    while (dels < end && types[dels] === 'del') dels++;
    let adds = dels;
    while (adds < end && types[adds] === 'add') adds++;
    const nDel = dels - i;
    const nAdd = adds - dels;
    for (let k = 0; k < Math.max(nDel, nAdd); k++) {
      out.push({ left: k < nDel ? i + k : null, right: k < nAdd ? dels + k : null });
    }
    i = adds;
  }
  return out;
}

// changePairs returns [delIndex, addIndex] for every del row that lines up
// with an add row; these are the candidates for word-level highlighting.
export function changePairs(types) {
  return splitPairs(types)
    .filter((p) => p.left !== null && p.right !== null && p.left !== p.right)
    .map((p) => [p.left, p.right]);
}

// changeBlocks returns the runs of consecutive changed rows — the "hunks"
// that next/previous-hunk navigation steps through — as {start, end}.
export function changeBlocks(types) {
  const out = [];
  for (let i = 0; i < types.length; i++) {
    if (types[i] === 'eq') continue;
    const start = i;
    while (i < types.length && types[i] !== 'eq') i++;
    out.push({ start, end: i });
  }
  return out;
}

// gapContaining returns the gap that hides row `index`, or null.
export function gapContaining(gaps, index) {
  return gaps.find((g) => index >= g.start && index < g.end) || null;
}

// uncover makes rows [start, end) visible, plus `context` rows either side:
// every gap overlapping them is cut back, and pieces too small to be worth
// a bar are shown as well. Returns the same array when nothing was hidden.
export function uncover(gaps, start, end, context = CONTEXT, minGap = MIN_GAP) {
  const lo = start - context;
  const hi = end + context;
  if (!gaps.some((g) => g.start < hi && g.end > lo)) return gaps;
  const out = [];
  for (const g of gaps) {
    if (g.start >= hi || g.end <= lo) {
      out.push(g);
      continue;
    }
    if (lo - g.start >= minGap) out.push({ start: g.start, end: lo });
    if (g.end - hi >= minGap) out.push({ start: hi, end: g.end });
  }
  return out;
}
