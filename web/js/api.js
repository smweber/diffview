// Thin fetch wrappers for the JSON API. Errors carry the server's message.

async function request(method, path, params = {}) {
  const query = new URLSearchParams();
  for (const [key, value] of Object.entries(params)) {
    if (value !== undefined && value !== null && value !== '') query.set(key, value);
  }
  const qs = query.toString();
  const res = await fetch(path + (qs ? '?' + qs : ''), { method });
  let body = null;
  try {
    body = await res.json();
  } catch {
    // fall through to the status check
  }
  if (!res.ok || body === null) {
    throw new Error((body && body.error) || `${method} ${path}: HTTP ${res.status}`);
  }
  return body;
}

export const api = {
  refresh: () => request('POST', '/api/refresh'),
  log: (revset, limit) => request('GET', '/api/log', { revset, limit }),
  diff: (from, to) => request('GET', '/api/diff', { from, to }),
  diffFile: (from, to, path) => request('GET', '/api/diff/file', { from, to, path }),
  file: (rev, path) => request('GET', '/api/file', { rev, path }),
  tree: (rev) => request('GET', '/api/tree', { rev }),
};
