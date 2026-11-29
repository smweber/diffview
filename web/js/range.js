// Pure selection arithmetic over the change list. No DOM in here.
//
// `changes` is /api/log's list: newest first, every change before its
// parents. A selection is {from, to}: the oldest and newest change, each
// named by its ref (format.js changeRef: the change id, or the commit id
// for a divergent change). Every id taken or returned here is a ref.
import { changeRef } from './format.js';

const indexOf = (changes, ref) => changes.findIndex((c) => changeRef(c) === ref);

// rangeBetween is the selection a shift-click asks for: from the anchor to
// the clicked change, whichever order they are listed in. The older end is
// the one listed later. Whether the changes between them really form one
// contiguous range is for jj to say. Returns null if either is not listed.
export function rangeBetween(changes, anchorId, targetId) {
  const a = indexOf(changes, anchorId);
  const b = indexOf(changes, targetId);
  if (a < 0 || b < 0) return null;
  return a >= b ? { from: anchorId, to: targetId } : { from: targetId, to: anchorId };
}

// step moves a selection one change older (dir < 0) or newer (dir > 0) and
// returns the id to select, or null at the end of the list. From a range it
// leaves from the matching end. "Older" is the first listed parent and
// "newer" the nearest listed child, so side branches are followed rather
// than jumped across; when the list does not show that relative (elided
// history), the neighbouring row is used.
export function step(changes, selection, dir) {
  if (changes.length === 0) return null;
  const id = dir < 0 ? selection.from : selection.to;
  const at = indexOf(changes, id);
  if (at < 0) return changeRef(changes[0]); // selection not listed: start at the top
  const here = changes[at];
  if (dir < 0) {
    for (const parent of here.parents || []) {
      const found = changes.find((c) => c.commitId === parent);
      if (found) return changeRef(found);
    }
    return at + 1 < changes.length ? changeRef(changes[at + 1]) : null;
  }
  for (let i = at - 1; i >= 0; i--) {
    if ((changes[i].parents || []).includes(here.commitId)) return changeRef(changes[i]);
  }
  return at > 0 ? changeRef(changes[at - 1]) : null;
}

// selectionOf turns /api/diff's `changes` (newest first) into {from, to}
// refs — the canonical form of whatever revsets were asked for.
export function selectionOf(diffChanges) {
  if (!diffChanges || diffChanges.length === 0) return null;
  return { from: changeRef(diffChanges[diffChanges.length - 1]), to: changeRef(diffChanges[0]) };
}
