// Pure encode/decode of the view state kept in the URL hash. No DOM in here.
//
//   #from=<change id>&to=<change id>&open=<path>&rev=<commit>&file=<path>&line=n42&log=<revset>
//
//   from, to   the selection, oldest and newest change id; `to` is left out
//              for a single change
//   open       a file shown in the code view (at `to`, unless `rev` is given)
//   rev        the commit `open` is shown at, when it is not the newest of
//              the selection (symbol navigation from the old side of a diff)
//   file       the diff file under the sticky header; left out at the top
//   line       the first line shown there: "n42" = new side, "o42" = old side
//   log        the revset typed into the change list, when not the default
//
// Values are percent-encoded; "/" is left readable.

const KEYS = ['from', 'to', 'open', 'rev', 'file', 'line', 'log'];

const encode = (value) => encodeURIComponent(value).replace(/%2F/g, '/');

function decode(value) {
  try {
    return decodeURIComponent(value);
  } catch {
    return value; // a stray "%": take the text as it is
  }
}

// parseHash reads a location.hash (with or without "#") into a route:
// {from, to, open, rev, file, side, line, log}, each null when absent. `to`
// defaults to `from`. Unknown keys and malformed values are ignored.
export function parseHash(hash) {
  const raw = {};
  for (const part of String(hash || '').replace(/^#/, '').split('&')) {
    const eq = part.indexOf('=');
    if (eq <= 0) continue;
    const key = part.slice(0, eq);
    if (KEYS.includes(key) && !(key in raw)) raw[key] = decode(part.slice(eq + 1));
  }
  const route = { from: null, to: null, open: null, rev: null, file: null, side: null, line: null, log: null };
  if (raw.from || raw.to) {
    route.from = raw.from || raw.to;
    route.to = raw.to || raw.from;
  }
  if (raw.open) route.open = raw.open;
  // Only an id: it goes to the server as a revision.
  if (raw.open && /^[a-z0-9]{1,64}$/.test(raw.rev || '')) route.rev = raw.rev;
  if (raw.file) route.file = raw.file;
  if (raw.log) route.log = raw.log;
  const m = /^([on])([1-9]\d{0,8})$/.exec(raw.line || '');
  if (m && (route.file || route.open)) {
    route.side = m[1] === 'o' ? 'old' : 'new';
    route.line = Number(m[2]);
  }
  return route;
}

// formatHash is the inverse: "" for an empty route, otherwise "#...".
export function formatHash(route) {
  const parts = [];
  const add = (key, value) => parts.push(key + '=' + encode(value));
  if (route.from) {
    add('from', route.from);
    if (route.to && route.to !== route.from) add('to', route.to);
  }
  if (route.open) add('open', route.open);
  if (route.open && route.rev) add('rev', route.rev);
  if (route.file) add('file', route.file);
  if (route.line && (route.file || route.open)) add('line', (route.side === 'old' ? 'o' : 'n') + route.line);
  if (route.log) add('log', route.log);
  return parts.length ? '#' + parts.join('&') : '';
}

// sameSelection compares the selection part of two routes.
export function sameSelection(a, b) {
  return (a.from || null) === (b.from || null) && (a.to || a.from || null) === (b.to || b.from || null);
}
