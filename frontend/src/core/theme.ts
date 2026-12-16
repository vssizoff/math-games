import { ref } from 'vue';

export type Theme = 'light' | 'dark';

const STORAGE_KEY = 'mg_theme';

function savedTheme(): Theme | null {
  try {
    const value = window.localStorage.getItem(STORAGE_KEY);
    return value === 'light' || value === 'dark' ? value : null;
  } catch {
    return null;
  }
}

function detectInitialTheme(): Theme {
  const saved = savedTheme();
  if (saved) return saved;
  if (typeof window !== 'undefined' && typeof window.matchMedia === 'function') {
    return window.matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light';
  }
  return 'light';
}

export const theme = ref<Theme>(detectInitialTheme());

export function applyTheme(value: Theme): void {
  if (typeof document === 'undefined') return;
  const root = document.documentElement;
  root.dataset.theme = value;
  root.style.colorScheme = value;
  const meta = document.querySelector('meta[name="color-scheme"]');
  if (meta) meta.setAttribute('content', value);
}

export function initTheme(): void {
  applyTheme(theme.value);
  if (typeof window === 'undefined' || typeof window.matchMedia !== 'function') return;
  const media = window.matchMedia('(prefers-color-scheme: dark)');
  const onChange = (event: MediaQueryListEvent) => {
    // Follow the OS preference only while the user has not chosen explicitly.
    if (savedTheme() !== null) return;
    theme.value = event.matches ? 'dark' : 'light';
    applyTheme(theme.value);
  };
  if (typeof media.addEventListener === 'function') {
    media.addEventListener('change', onChange);
  } else if (typeof (media as any).addListener === 'function') {
    (media as any).addListener(onChange);
  }
}

export function toggleTheme(): void {
  const next: Theme = theme.value === 'dark' ? 'light' : 'dark';
  theme.value = next;
  applyTheme(next);
  try {
    window.localStorage.setItem(STORAGE_KEY, next);
  } catch {
    // storage may be unavailable (private mode); theme still applies for the session.
  }
}
