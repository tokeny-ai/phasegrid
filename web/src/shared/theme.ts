import { useCallback, useEffect, useState } from 'react';

export type PhaseGridTheme = 'light' | 'dark';

const STORAGE_KEY = 'phasegrid_theme';
const THEME_EVENT = 'phasegrid:theme-change';

export function readStoredTheme(): PhaseGridTheme {
  if (typeof window === 'undefined') return 'light';
  try {
    const saved = window.localStorage.getItem(STORAGE_KEY);
    if (saved === 'dark' || saved === 'light') return saved;
  } catch {
    // ignore storage failures
  }
  return 'light';
}

export function applyPhaseGridTheme(theme: PhaseGridTheme): void {
  if (typeof document === 'undefined') return;
  const isDark = theme === 'dark';
  document.documentElement.classList.toggle('dark', isDark);
  document.documentElement.dataset.theme = theme;
  document.documentElement.style.colorScheme = theme;
  if (document.body) {
    document.body.dataset.theme = theme;
  }
  try {
    window.localStorage.setItem(STORAGE_KEY, theme);
  } catch {
    // ignore storage failures
  }
  window.dispatchEvent(new CustomEvent<PhaseGridTheme>(THEME_EVENT, { detail: theme }));
}

export function usePhaseGridTheme(): {
  theme: PhaseGridTheme;
  isDark: boolean;
  setTheme: (next: PhaseGridTheme) => void;
  toggleTheme: () => void;
} {
  const [theme, setThemeState] = useState<PhaseGridTheme>(() => readStoredTheme());

  useEffect(() => {
    const initial = readStoredTheme();
    document.documentElement.classList.toggle('dark', initial === 'dark');
    document.documentElement.dataset.theme = initial;
    document.documentElement.style.colorScheme = initial;
    if (document.body) document.body.dataset.theme = initial;

    const onSync = (e: Event) => {
      const next = (e as CustomEvent<PhaseGridTheme>).detail;
      if (next === 'dark' || next === 'light') {
        setThemeState(next);
      }
    };
    const onStorage = (e: StorageEvent) => {
      if (e.key === STORAGE_KEY && (e.newValue === 'dark' || e.newValue === 'light')) {
        setThemeState(e.newValue);
        document.documentElement.classList.toggle('dark', e.newValue === 'dark');
        document.documentElement.dataset.theme = e.newValue;
        document.documentElement.style.colorScheme = e.newValue;
      }
    };
    window.addEventListener(THEME_EVENT, onSync);
    window.addEventListener('storage', onStorage);
    return () => {
      window.removeEventListener(THEME_EVENT, onSync);
      window.removeEventListener('storage', onStorage);
    };
  }, []);

  const setTheme = useCallback((next: PhaseGridTheme) => {
    setThemeState(next);
    applyPhaseGridTheme(next);
  }, []);

  const toggleTheme = useCallback(() => {
    setThemeState((prev) => {
      const next: PhaseGridTheme = prev === 'dark' ? 'light' : 'dark';
      applyPhaseGridTheme(next);
      return next;
    });
  }, []);

  return { theme, isDark: theme === 'dark', setTheme, toggleTheme };
}
