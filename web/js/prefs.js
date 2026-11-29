// Per-browser settings in localStorage, all under the "diffview." prefix.
// Storage may be unavailable (private mode, blocked): reads then give the
// fallback and writes last only for this page.
export const prefs = {
  get(key, fallback) {
    try {
      return localStorage.getItem('diffview.' + key) ?? fallback;
    } catch {
      return fallback;
    }
  },
  set(key, value) {
    try {
      localStorage.setItem('diffview.' + key, value);
    } catch {
      // storage unavailable
    }
  },
  getJSON(key, fallback) {
    try {
      const value = JSON.parse(this.get(key, 'null'));
      return value ?? fallback;
    } catch {
      return fallback;
    }
  },
  setJSON(key, value) {
    this.set(key, JSON.stringify(value));
  },
};
