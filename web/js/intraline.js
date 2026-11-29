// Applies word-diff ranges to rendered code cells.
import { wordDiff } from './worddiff.js';

// markPair highlights what differs between a removed line and the added line
// it lines up with. Both arguments are code cells whose text is the line.
export function markPair(delCell, addCell) {
  const d = wordDiff(delCell.textContent, addCell.textContent);
  if (!d) return;
  wrapRanges(delCell, d.old);
  wrapRanges(addCell, d.new);
}

// wrapRanges wraps the character ranges [[start, end], ...] of el's text in
// <span class="wd">, splitting text nodes inside the syntax spans as needed.
export function wrapRanges(el, ranges) {
  if (ranges.length === 0) return;
  const walker = document.createTreeWalker(el, NodeFilter.SHOW_TEXT);
  const nodes = [];
  let offset = 0;
  for (let n = walker.nextNode(); n; n = walker.nextNode()) {
    nodes.push({ node: n, start: offset, end: offset + n.data.length });
    offset += n.data.length;
  }
  for (const { node, start, end } of nodes) {
    const parts = ranges
      .map(([s, e]) => [Math.max(s, start) - start, Math.min(e, end) - start])
      .filter(([s, e]) => e > s);
    // Back to front, so earlier offsets in this node stay valid.
    for (const [s, e] of parts.reverse()) {
      const mid = node.splitText(s);
      mid.splitText(e - s);
      const span = document.createElement('span');
      span.className = 'wd';
      mid.replaceWith(span);
      span.append(mid);
    }
  }
}
