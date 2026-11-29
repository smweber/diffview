// View state <-> URL hash. Selection changes push a history entry; position
// updates while scrolling replace the current one.
import { parseHash, formatHash } from './hash.js';

// createRouter calls onNavigate(route) when the user goes back or forward,
// or edits the hash by hand — never for its own push/replace.
export function createRouter(onNavigate) {
  window.addEventListener('popstate', () => onNavigate(parseHash(location.hash)));

  function write(route, push) {
    const hash = formatHash(route);
    if (hash === location.hash) return;
    // An empty hash still needs a URL to replace the old one with.
    const url = location.pathname + location.search + hash;
    try {
      if (push) history.pushState(null, '', url);
      else history.replaceState(null, '', url);
    } catch {
      // Browsers throttle history calls; a missed position update is harmless.
    }
  }

  return {
    read: () => parseHash(location.hash),
    push: (route) => write(route, true),
    replace: (route) => write(route, false),
  };
}
