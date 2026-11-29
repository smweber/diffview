// Pure parsing of jj's text graph into something that can be drawn. No DOM
// in here.
//
// /api/log gives every change the slice of `jj log`'s graph that belongs to
// it: the prefix of its own line ("│ ○  "), then the lines down to the next
// change ("├─╯", "│ │", "~  (elided revisions)"). Printed as text, those
// box-drawing characters only join up if the font's cell exactly fills the
// row, which it does not. So the characters are read as what they mean —
// which edges of its cell each one connects — and the list draws the lines
// itself, rails running the full height of each row.

// Which edges of its cell a line character reaches: u(p), d(own), l(eft),
// r(ight). Both of jj's unicode styles (curved, square) are covered.
const RAILS = {
  '│': 'ud', '─': 'lr', '├': 'udr', '┤': 'udl', '┬': 'lrd', '┴': 'lru', '┼': 'udlr',
  '╭': 'dr', '┌': 'dr', '╮': 'dl', '┐': 'dl', '╯': 'ul', '┘': 'ul', '╰': 'ur', '└': 'ur',
};

// The glyphs jj puts where a change (or a cut in the history) sits.
const NODES = { '@': 'wc', '○': 'normal', '◆': 'immutable', '×': 'conflict', '~': 'elided' };

// splitLine separates a graph line into its drawing characters and any text
// after them ("(elided revisions)").
function splitLine(line) {
  const chars = [...line];
  let end = 0;
  for (; end < chars.length; end++) {
    const ch = chars[end];
    if (ch === ' ' || RAILS[ch]) continue;
    // A node glyph has a space or a line after it; "@" or "~" opening a
    // word is text.
    if (NODES[ch] && (end + 1 === chars.length || chars[end + 1] === ' ' || RAILS[chars[end + 1]])) continue;
    break;
  }
  return { glyphs: chars.slice(0, end), label: chars.slice(end).join('').trim() };
}

// layoutGraph takes the `graph` of every listed change, in order, and
// returns one entry per change:
//
//   {lines, cols, cells: [{line, col, up, down, left, right, node}], labels}
//
// `lines` is how many text lines tall the change's row is (at least two:
// description and details), `cols` the width in characters (the same for
// all, so the text beside the graph lines up). Each cell says which of its
// edges a line reaches; `node` is null for a plain rail or one of "wc",
// "normal", "immutable", "conflict", "elided". `labels[line]` is the text
// jj printed on that line, usually "".
//
// Returns null when the input is not a graph this understands (no graph at
// all, or jj's ascii style); the caller then prints the text as it is.
export function layoutGraph(graphs) {
  if (!graphs.length || graphs.some((g) => !g || !g.length)) return null;
  // One grid for the whole list: a cell's connections depend on the rows
  // above and below, which may belong to neighbouring changes.
  const grid = []; // rows of {glyphs, label, owner}
  const owners = graphs.map((lines, owner) => {
    const rows = lines.map((line) => ({ ...splitLine(line), owner, padded: false }));
    const first = rows[0].glyphs.findIndex((ch) => NODES[ch]);
    if (first < 0) return null; // every change's own line must hold its node
    // A change's row is two text lines tall even if jj drew only one.
    if (rows.length < 2) rows.push({ glyphs: [], label: '', owner, padded: true });
    const start = grid.length;
    grid.push(...rows);
    return { start, lines: rows.length };
  });
  if (owners.includes(null)) return null;

  const at = (r, c) => (r >= 0 && r < grid.length ? grid[r].glyphs[c] : undefined) || ' ';
  const isNode = (ch) => Boolean(NODES[ch]);
  // reaches(r, c, edge): the character there draws a line to that edge. A
  // node takes whatever its neighbours offer, so towards a rail it counts
  // as reaching.
  const reaches = (r, c, edge) => {
    const ch = at(r, c);
    return isNode(ch) || (RAILS[ch] || '').includes(edge);
  };
  // Rows added as padding carry the rails straight through.
  grid.forEach((row, r) => {
    if (!row.padded) return;
    const width = Math.max(grid[r - 1].glyphs.length, r + 1 < grid.length ? grid[r + 1].glyphs.length : 0);
    for (let c = 0; c < width; c++) {
      row.glyphs[c] = reaches(r - 1, c, 'd') && r + 1 < grid.length && reaches(r + 1, c, 'u') ? '│' : ' ';
    }
  });

  let cols = 0;
  for (const row of grid) {
    let n = row.glyphs.length;
    while (n > 0 && row.glyphs[n - 1] === ' ') n--;
    cols = Math.max(cols, n);
  }

  return owners.map(({ start, lines }) => {
    const cells = [];
    const labels = [];
    for (let line = 0; line < lines; line++) {
      const r = start + line;
      labels.push(grid[r].label);
      for (let col = 0; col < cols; col++) {
        const ch = at(r, col);
        if (ch === ' ') continue;
        if (isNode(ch)) {
          cells.push({
            line, col, node: NODES[ch],
            up: reaches(r - 1, col, 'd') && at(r - 1, col) !== ' ',
            down: reaches(r + 1, col, 'u') && at(r + 1, col) !== ' ',
            left: (RAILS[at(r, col - 1)] || '').includes('r'),
            right: (RAILS[at(r, col + 1)] || '').includes('l'),
          });
        } else {
          // A rail also takes a line that a neighbouring rail sends its
          // way. jj draws "╭─┤" under a rail that in fact carries on down
          // ("├─┤"); in a terminal that is a hairline gap, drawn it would
          // be a visible break.
          const e = RAILS[ch];
          const rail = (r2, c2, edge) => (RAILS[at(r2, c2)] || '').includes(edge);
          cells.push({
            line, col, node: null,
            up: e.includes('u') || rail(r - 1, col, 'd'),
            down: e.includes('d') || rail(r + 1, col, 'u'),
            left: e.includes('l') || rail(r, col - 1, 'r'),
            right: e.includes('r') || rail(r, col + 1, 'l'),
          });
        }
      }
    }
    return { lines, cols, cells, labels };
  });
}

// railPath turns a layout's rail cells into SVG path data, on a grid of
// w × h pixel cells. Lines run from the cell's centre to each connected
// edge; a plain corner (two edges at a right angle) is rounded. Around a
// node the lines stop `gap` pixels short of the centre, leaving room for
// the node's shape.
export function railPath(cells, w, h, gap = 0) {
  const out = [];
  for (const cell of cells) {
    const x0 = cell.col * w;
    const y0 = cell.line * h;
    const cx = x0 + w / 2;
    const cy = y0 + h / 2;
    const ends = { up: [cx, y0], down: [cx, y0 + h], left: [x0, cy], right: [x0 + w, cy] };
    const on = Object.keys(ends).filter((edge) => cell[edge]);
    const corner = !cell.node && on.length === 2 && (cell.up || cell.down) && (cell.left || cell.right);
    if (corner) {
      const [a, b] = on.map((edge) => ends[edge]);
      out.push(`M${a[0]} ${a[1]}Q${cx} ${cy} ${b[0]} ${b[1]}`);
      continue;
    }
    for (const edge of on) {
      const [ex, ey] = ends[edge];
      const stop = cell.node ? gap : 0;
      // The inner end: the centre, pulled back towards the edge by `stop`.
      const ix = cx + Math.sign(ex - cx) * Math.min(stop, Math.abs(ex - cx));
      const iy = cy + Math.sign(ey - cy) * Math.min(stop, Math.abs(ey - cy));
      out.push(`M${ex} ${ey}L${ix} ${iy}`);
    }
  }
  return out.join('');
}
