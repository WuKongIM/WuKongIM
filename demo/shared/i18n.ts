export const DEMO_LOCALES = [
  'en',
  'zh-CN',
  'zh-TW',
  'ja',
  'ko',
  'es',
  'pt-BR',
  'ru',
] as const;

export type DemoLocale = (typeof DEMO_LOCALES)[number];

export const DEMO_LOCALE_LABELS: Record<DemoLocale, string> = {
  en: 'English',
  'zh-CN': '简体中文',
  'zh-TW': '繁體中文',
  ja: '日本語',
  ko: '한국어',
  es: 'Español',
  'pt-BR': 'Português',
  ru: 'Русский',
};

export const DEMO_LOCALE_STORAGE_KEY = 'wk-demo-lang';

export type BrowserLanguages = {
  languages?: readonly string[];
  language?: string;
};

export type LocaleChangeListener = (locale: DemoLocale) => void;

const VALID_TAG_RE = /^[a-z]{2,3}(?:-[a-z0-9]{2,8})*$/;

export function normalizeDemoLocale(raw?: string | null): DemoLocale | null {
  if (typeof raw !== 'string') return null;
  const cleaned = raw.trim().toLowerCase().replace(/_/g, '-');
  if (!cleaned || !VALID_TAG_RE.test(cleaned)) return null;
  const parts = cleaned.split('-');
  const primary = parts[0];
  if (primary === 'en') return 'en';
  if (primary === 'zh') {
    if (
      parts.includes('hant') ||
      parts.includes('tw') ||
      parts.includes('hk') ||
      parts.includes('mo')
    ) {
      return 'zh-TW';
    }
    return 'zh-CN';
  }
  if (primary === 'ja') return 'ja';
  if (primary === 'ko') return 'ko';
  if (primary === 'es') return 'es';
  if (primary === 'pt') return 'pt-BR';
  if (primary === 'ru') return 'ru';
  return null;
}

export function detectDemoLocale(options?: {
  urlLang?: string | null;
  storedLang?: string | null;
  browser?: BrowserLanguages;
}): DemoLocale {
  const fromUrl = normalizeDemoLocale(options?.urlLang);
  if (fromUrl) return fromUrl;

  const fromStorage = normalizeDemoLocale(options?.storedLang);
  if (fromStorage) return fromStorage;

  const languages = [
    ...(options?.browser?.languages ?? []),
    options?.browser?.language ?? '',
  ];
  for (const tag of languages) {
    const matched = normalizeDemoLocale(tag);
    if (matched) return matched;
  }
  return 'en';
}

function safeReadStorage(key: string): string | null {
  try {
    if (typeof window === 'undefined' || !window.localStorage) return null;
    return window.localStorage.getItem(key);
  } catch {
    return null;
  }
}

function safeWriteStorage(key: string, value: string): void {
  try {
    if (typeof window === 'undefined' || !window.localStorage) return;
    window.localStorage.setItem(key, value);
  } catch {
    // Ignore private browsing or storage quota errors.
  }
}

let activeLocale: DemoLocale = 'en';
let initialized = false;
let homeLinkHookInstalled = false;
const listeners = new Set<LocaleChangeListener>();

function applyDocumentLang(locale: DemoLocale): void {
  if (typeof document !== 'undefined' && document.documentElement) {
    document.documentElement.lang = locale;
  }
}

function installCrossOriginHomeHook(): void {
  if (homeLinkHookInstalled || typeof document === 'undefined' || typeof window === 'undefined') {
    return;
  }
  homeLinkHookInstalled = true;
  document.addEventListener('click', (event) => {
    if (
      event.defaultPrevented ||
      event.button !== 0 ||
      event.metaKey ||
      event.ctrlKey ||
      event.shiftKey ||
      event.altKey
    ) {
      return;
    }
    const target = event.target as HTMLElement | null;
    const link = target?.closest?.('a[data-demo-home]') as HTMLAnchorElement | null;
    if (!link || !link.href) return;
    try {
      const dest = new URL(link.href, window.location.origin);
      // Same-origin pages share localStorage directly; only cross-port loopback links need ?lang=.
      if (dest.origin === window.location.origin) return;
      if (!['127.0.0.1', 'localhost', '[::1]'].includes(dest.hostname)) return;
      dest.searchParams.set('lang', activeLocale);
      event.preventDefault();
      window.location.href = dest.href;
    } catch {
      // Fall back to default link navigation.
    }
  });
}

export function initDemoLocale(): DemoLocale {
  if (typeof window === 'undefined') {
    activeLocale = 'en';
    initialized = true;
    return activeLocale;
  }
  const urlLang = new URLSearchParams(window.location.search).get('lang');
  const explicitUrl = normalizeDemoLocale(urlLang);
  const storedLang = safeReadStorage(DEMO_LOCALE_STORAGE_KEY);
  activeLocale = detectDemoLocale({
    urlLang,
    storedLang,
    browser: typeof navigator === 'undefined' ? undefined : navigator,
  });
  if (explicitUrl) {
    safeWriteStorage(DEMO_LOCALE_STORAGE_KEY, explicitUrl);
  }
  initialized = true;
  applyDocumentLang(activeLocale);
  installCrossOriginHomeHook();
  return activeLocale;
}

export function getDemoLocale(): DemoLocale {
  if (!initialized) return initDemoLocale();
  return activeLocale;
}

export function setDemoLocale(next: DemoLocale): DemoLocale {
  const normalized = normalizeDemoLocale(next) ?? 'en';
  const changed = !initialized || activeLocale !== normalized;
  activeLocale = normalized;
  initialized = true;
  safeWriteStorage(DEMO_LOCALE_STORAGE_KEY, normalized);
  applyDocumentLang(normalized);
  if (typeof window !== 'undefined' && typeof history !== 'undefined') {
    try {
      const url = new URL(window.location.href);
      url.searchParams.set('lang', normalized);
      history.replaceState(history.state, '', url.pathname + url.search + url.hash);
    } catch {
      // Ignore history restrictions in non-standard contexts.
    }
  }
  if (changed) {
    listeners.forEach((listener) => {
      try {
        listener(normalized);
      } catch {
        // Keep other listeners running.
      }
    });
  }
  return normalized;
}

export function onDemoLocaleChange(listener: LocaleChangeListener): () => void {
  listeners.add(listener);
  return () => {
    listeners.delete(listener);
  };
}

export function withDemoLang(rawUrl: string, locale?: DemoLocale): string {
  const lang = locale ?? getDemoLocale();
  try {
    const base = typeof window !== 'undefined' ? window.location.origin : 'http://127.0.0.1';
    const isAbsolute = /^https?:\/\//i.test(rawUrl);
    const parsed = new URL(rawUrl, base);
    parsed.searchParams.set('lang', lang);
    return isAbsolute ? parsed.href : parsed.pathname + parsed.search + parsed.hash;
  } catch {
    return rawUrl;
  }
}

export function demoLangHeaders(locale?: DemoLocale): Record<string, string> {
  const lang = locale ?? getDemoLocale();
  return {
    'X-WK-Demo-Lang': lang,
    'Accept-Language': lang,
  };
}

export function formatTemplate(
  template: string,
  params?: Record<string, string | number>,
): string {
  if (!params) return template;
  return template.replace(/\{(\w+)\}/g, (match, key) =>
    Object.prototype.hasOwnProperty.call(params, key) ? String(params[key]) : match,
  );
}

export function createTranslator<T extends Record<string, string>>(
  catalog: Record<DemoLocale, T>,
): {
  t: (key: keyof T, params?: Record<string, string | number>) => string;
  tFor: (locale: DemoLocale, key: keyof T, params?: Record<string, string | number>) => string;
  locale: () => DemoLocale;
} {
  const tFor = (
    locale: DemoLocale,
    key: keyof T,
    params?: Record<string, string | number>,
  ): string => {
    const table = catalog[locale] ?? catalog.en;
    const raw = table[key] ?? catalog.en[key] ?? String(key);
    return formatTemplate(raw, params);
  };
  return {
    t: (key, params) => tFor(getDemoLocale(), key, params),
    tFor,
    locale: () => getDemoLocale(),
  };
}

export const LANGUAGE_SWITCHER_ARIA: Record<DemoLocale, string> = {
  en: 'Language',
  'zh-CN': '切换语言',
  'zh-TW': '切換語言',
  ja: '言語を切り替え',
  ko: '언어 선택',
  es: 'Idioma',
  'pt-BR': 'Idioma',
  ru: 'Язык',
};

export function createLanguageSwitcher(options?: {
  className?: string;
  id?: string;
  onChange?: (locale: DemoLocale) => void;
}): HTMLSelectElement {
  const current = getDemoLocale();
  const select = document.createElement('select');
  select.className = options?.className
    ? `demo-lang-select ${options.className}`
    : 'demo-lang-select';
  if (options?.id) select.id = options.id;
  select.setAttribute('data-demo-lang-select', '');
  select.setAttribute('aria-label', LANGUAGE_SWITCHER_ARIA[current]);

  for (const code of DEMO_LOCALES) {
    const option = document.createElement('option');
    option.value = code;
    option.textContent = DEMO_LOCALE_LABELS[code];
    option.selected = code === current;
    select.append(option);
  }

  select.addEventListener('change', () => {
    const chosen = normalizeDemoLocale(select.value) ?? 'en';
    setDemoLocale(chosen);
    options?.onChange?.(chosen);
  });

  onDemoLocaleChange((next) => {
    select.value = next;
    select.setAttribute('aria-label', LANGUAGE_SWITCHER_ARIA[next]);
  });

  return select;
}

export function renderLanguageSwitcherHTML(id = 'demo-lang-select'): string {
  const current = getDemoLocale();
  const opts = DEMO_LOCALES.map(
    (code) =>
      `<option value="${code}"${code === current ? ' selected' : ''}>${DEMO_LOCALE_LABELS[code]}</option>`,
  ).join('');
  return `<select id="${id}" class="demo-lang-select" data-demo-lang-select aria-label="${LANGUAGE_SWITCHER_ARIA[current]}">${opts}</select>`;
}

export function bindLanguageSwitcher(
  root: ParentNode = document,
  onChange?: (locale: DemoLocale) => void,
): void {
  const selects = root.querySelectorAll<HTMLSelectElement>('select[data-demo-lang-select]');
  const current = getDemoLocale();
  selects.forEach((select) => {
    select.value = current;
    select.setAttribute('aria-label', LANGUAGE_SWITCHER_ARIA[current]);
    if (select.dataset.demoLangBound === '1') return;
    select.dataset.demoLangBound = '1';
    select.addEventListener('change', () => {
      const chosen = normalizeDemoLocale(select.value) ?? 'en';
      setDemoLocale(chosen);
      onChange?.(chosen);
    });
  });
}
