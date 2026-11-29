// Pure text formatting helpers. No DOM in here.

export function firstLine(text) {
  return String(text || '').split('\n')[0];
}

// relativeAge renders an RFC 3339 timestamp as "5m ago", "3d ago", ...
// relative to `now` (milliseconds). Unparseable input gives "".
export function relativeAge(timestamp, now = Date.now()) {
  const then = Date.parse(timestamp);
  if (Number.isNaN(then)) return '';
  const s = Math.max(0, Math.round((now - then) / 1000));
  if (s < 45) return 'just now';
  const units = [
    ['y', 365 * 86400],
    ['mo', 30 * 86400],
    ['w', 7 * 86400],
    ['d', 86400],
    ['h', 3600],
    ['m', 60],
  ];
  for (const [name, size] of units) {
    if (s >= size) return `${Math.floor(s / size)}${name} ago`;
  }
  return '1m ago';
}

// changeRef is the revset that names a change in requests, the URL and
// stored keys: its change id, or — when the change is divergent, so that
// jj rejects the bare id as ambiguous — the commit id of that version.
export function changeRef(change) {
  return change.divergent ? change.commitId : change.changeId;
}

// shortChangeId splits a change id for display: at least 8 characters, of
// which `prefix` is jj's shortest unique prefix (emphasised) and `rest` the
// remainder.
export function shortChangeId(change) {
  const id = change.changeId.slice(0, Math.max(8, (change.changePrefix || '').length));
  const prefix = (change.changePrefix || '').slice(0, id.length);
  return { prefix, rest: id.slice(prefix.length) };
}
