// Word-level diff of two lines, used to highlight what changed inside a
// modified line. Pure: works on plain strings and returns character ranges.

const TOKEN = /[\p{L}\p{N}_]+|\s+|[^\p{L}\p{N}_\s]/gu;
const MAX_CELLS = 250000; // cap on the LCS table (tokens in a × tokens in b)
const MIN_SIMILARITY = 0.35;

export function tokenize(line) {
  const tokens = [];
  for (const m of line.matchAll(TOKEN)) {
    tokens.push({ text: m[0], start: m.index, end: m.index + m[0].length });
  }
  return tokens;
}

// wordDiff compares oldLine with newLine and returns
// {old: [[start, end], ...], new: [[start, end], ...]}: the changed character
// ranges on each side (end exclusive). It returns null when the lines have
// too little in common for the highlight to mean anything, or are too long.
export function wordDiff(oldLine, newLine, minSimilarity = MIN_SIMILARITY) {
  if (oldLine === newLine) return { old: [], new: [] };
  const a = tokenize(oldLine);
  const b = tokenize(newLine);
  if (a.length * b.length > MAX_CELLS) return null;

  const { keepA, keepB } = lcs(a, b);
  const weight = (tokens, keep) => {
    let all = 0;
    let kept = 0;
    tokens.forEach((t, i) => {
      if (/^\s/.test(t.text)) return;
      all += t.text.length;
      if (keep[i]) kept += t.text.length;
    });
    return { all, kept };
  };
  const wa = weight(a, keepA);
  const wb = weight(b, keepB);
  const longest = Math.max(wa.all, wb.all);
  if (longest > 0 && wa.kept / longest < minSimilarity) return null;

  return { old: ranges(a, keepA, oldLine), new: ranges(b, keepB, newLine) };
}

// lcs marks the tokens of a and b that belong to a longest common subsequence.
function lcs(a, b) {
  const n = a.length;
  const m = b.length;
  const width = m + 1;
  const table = new Uint32Array((n + 1) * width);
  for (let i = n - 1; i >= 0; i--) {
    for (let j = m - 1; j >= 0; j--) {
      table[i * width + j] =
        a[i].text === b[j].text
          ? table[(i + 1) * width + j + 1] + 1
          : Math.max(table[(i + 1) * width + j], table[i * width + j + 1]);
    }
  }
  const keepA = new Array(n).fill(false);
  const keepB = new Array(m).fill(false);
  let i = 0;
  let j = 0;
  while (i < n && j < m) {
    if (a[i].text === b[j].text) {
      keepA[i] = keepB[j] = true;
      i++;
      j++;
    } else if (table[(i + 1) * width + j] >= table[i * width + j + 1]) {
      i++;
    } else {
      j++;
    }
  }
  return { keepA, keepB };
}

// ranges turns the tokens not kept into character ranges, joining ranges
// that touch or are separated only by whitespace so highlights do not flicker
// word by word.
function ranges(tokens, keep, line) {
  const out = [];
  tokens.forEach((t, i) => {
    if (keep[i]) return;
    const last = out[out.length - 1];
    if (last && /^\s*$/.test(line.slice(last[1], t.start))) {
      last[1] = t.end;
    } else {
      out.push([t.start, t.end]);
    }
  });
  return out;
}
