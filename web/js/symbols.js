// Pure helpers for symbol navigation: which name is at a place in a line,
// where a name occurs, how results are grouped and where one of them is
// shown. No DOM, no network in here. Offsets are JavaScript string indexes
// (UTF-16 code units) — exactly what the server's `col` and LSP count.
//
// The rules for what a name is mirror internal/symbols in Go: letters,
// digits and "_" in any script; not digits and underscores alone.

export const MAX_NAME = 100; // characters; the server allows 100 bytes

const WORD = /[\p{L}\p{Nd}_]/u;
const NAMED = /[\p{L}]/u;

export function isName(s) {
  if (typeof s !== 'string' || s === '' || s.length > MAX_NAME) return false;
  for (const ch of s) if (!WORD.test(ch)) return false;
  return NAMED.test(s);
}

// charBefore / charAt read one character (a whole surrogate pair) ending
// before, or starting at, index i.
function charBefore(text, i) {
  if (i <= 0) return '';
  const low = text.charCodeAt(i - 1);
  if (low >= 0xdc00 && low <= 0xdfff && i >= 2) {
    const high = text.charCodeAt(i - 2);
    if (high >= 0xd800 && high <= 0xdbff) return text.slice(i - 2, i);
  }
  return text[i - 1];
}

function charAt(text, i) {
  if (i >= text.length) return '';
  const cp = text.codePointAt(i);
  return String.fromCodePoint(cp);
}

// wordAt returns the name around index `offset` of `text`: the run of word
// characters containing the character at offset or, failing that, ending
// right before it. {word, start, end} or null.
export function wordAt(text, offset) {
  if (typeof text !== 'string' || !Number.isInteger(offset) || offset < 0 || offset > text.length) return null;
  // An index between the halves of a pair means that character.
  const here = text.charCodeAt(offset);
  if (here >= 0xdc00 && here <= 0xdfff && offset > 0) {
    const prev = text.charCodeAt(offset - 1);
    if (prev >= 0xd800 && prev <= 0xdbff) offset--;
  }
  let start = offset;
  let end = offset;
  for (let ch = charAt(text, end); ch && WORD.test(ch); ch = charAt(text, end)) end += ch.length;
  for (let ch = charBefore(text, start); ch && WORD.test(ch); ch = charBefore(text, start)) start -= ch.length;
  const word = text.slice(start, end);
  return isName(word) ? { word, start, end } : null;
}

// firstWord finds the first name inside text[from, to) — what a selection
// that starts in white space, or covers `foo(bar)`, means.
export function firstWord(text, from, to) {
  for (let i = Math.max(0, from); i < Math.min(to, text.length); ) {
    const ch = charAt(text, i);
    if (WORD.test(ch)) {
      const w = wordAt(text, i);
      if (w) return w;
      // A number: skip it whole.
      while (i < text.length && WORD.test(charAt(text, i))) i += charAt(text, i).length;
      continue;
    }
    i += ch.length || 1;
  }
  return from === to ? wordAt(text, from) : null;
}

// occurrences returns the start indexes of `name` in `text` as a whole word.
export function occurrences(text, name) {
  const out = [];
  if (!name) return out;
  for (let from = 0; ; ) {
    const at = text.indexOf(name, from);
    if (at < 0) return out;
    const end = at + name.length;
    const before = charBefore(text, at);
    const after = charAt(text, end);
    if (!(before && WORD.test(before)) && !(after && WORD.test(after))) out.push(at);
    from = at + (charAt(text, at).length || 1);
  }
}

// markParts splits text into [{text, mark}] with every whole-word
// occurrence of name marked, for drawing a snippet.
export function markParts(text, name) {
  const parts = [];
  let last = 0;
  for (const at of occurrences(text, name)) {
    if (at < last) continue;
    if (at > last) parts.push({ text: text.slice(last, at), mark: false });
    parts.push({ text: name, mark: true });
    last = at + name.length;
  }
  if (last < text.length) parts.push({ text: text.slice(last), mark: false });
  return parts;
}

// groupByFile turns a ranked item list into [{path, external, items}],
// files in order of first appearance — which keeps the server's ranking
// (the file looked up from, its directory, the rest).
export function groupByFile(items) {
  const groups = [];
  const byKey = new Map();
  for (const item of items) {
    const key = (item.external ? 'x:' : 'r:') + item.path;
    let g = byKey.get(key);
    if (!g) {
      g = { path: item.path, external: Boolean(item.external), items: [] };
      byKey.set(key, g);
      groups.push(g);
    }
    g.items.push(item);
  }
  return groups;
}

// jumpTarget decides whether a definition lookup goes straight somewhere:
// only when there is exactly one definition, it can be opened, and it is
// not the very line the lookup started from. Returns that item or null.
// Weak definitions of the text search (fields, grouped members, locals —
// `weak` on the item) never count: one `func Total` beside a field
// `Total int` still jumps to the func, and weak ones alone only list (a
// local `lines :=` in another function is no place to be taken to).
export function jumpTarget(defs, origin) {
  if (!Array.isArray(defs)) return null;
  const strong = defs.filter((d) => !d.weak);
  if (strong.length !== 1) return null;
  const only = strong[0];
  if (only.external) return null;
  if (origin && only.path === origin.path && only.line === origin.line) return null;
  return only;
}

// navTarget says where a line of `path` at commit `rev` is shown:
//   {kind: 'diff', path, side}   a line the diff on screen has — path is
//                                the diff's key for the file
//   {kind: 'code', rev, path}    anything else: the plain code view at rev
// sel = {toCommit, oldCommit, files}: the newest commit of the selection,
// the commit its old side shows (first parent of the oldest change; null
// if none) and /api/diff's file list.
export function navTarget({ rev, path }, sel) {
  const files = sel.files || [];
  if (rev === sel.toCommit) {
    const f = files.find((x) => x.path === path && x.status !== 'D' && !x.binary);
    if (f) return { kind: 'diff', path: f.path, side: 'new' };
  } else if (sel.oldCommit && rev === sel.oldCommit) {
    const f = files.find((x) => (x.oldPath || x.path) === path && x.status !== 'A' && !x.binary);
    if (f) return { kind: 'diff', path: f.path, side: 'old' };
  }
  return { kind: 'code', rev, path };
}

// shortPath cuts a long path at its left end for display.
export function shortPath(path, max = 60) {
  if (path.length <= max) return path;
  const tail = path.slice(path.length - max + 1);
  const slash = tail.indexOf('/');
  return '…' + (slash > 0 && slash < 20 ? tail.slice(slash) : tail);
}
