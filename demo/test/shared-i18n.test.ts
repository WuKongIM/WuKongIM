import assert from 'node:assert/strict';
import test from 'node:test';

import {
  DEMO_LOCALES,
  DEMO_LOCALE_LABELS,
  createTranslator,
  detectDemoLocale,
  formatTemplate,
  normalizeDemoLocale,
  withDemoLang,
} from '../shared/i18n.ts';

test('normalizeDemoLocale handles all 8 canonical locales and common aliases', () => {
  assert.equal(normalizeDemoLocale('en'), 'en');
  assert.equal(normalizeDemoLocale('en-US'), 'en');
  assert.equal(normalizeDemoLocale('EN_gb'), 'en');

  assert.equal(normalizeDemoLocale('zh'), 'zh-CN');
  assert.equal(normalizeDemoLocale('zh-CN'), 'zh-CN');
  assert.equal(normalizeDemoLocale('zh_cn'), 'zh-CN');
  assert.equal(normalizeDemoLocale('zh-SG'), 'zh-CN');
  assert.equal(normalizeDemoLocale('zh-Hans'), 'zh-CN');

  assert.equal(normalizeDemoLocale('zh-TW'), 'zh-TW');
  assert.equal(normalizeDemoLocale('zh-HK'), 'zh-TW');
  assert.equal(normalizeDemoLocale('zh-MO'), 'zh-TW');
  assert.equal(normalizeDemoLocale('zh-Hant'), 'zh-TW');
  assert.equal(normalizeDemoLocale('zh-Hant-TW'), 'zh-TW');

  assert.equal(normalizeDemoLocale('ja'), 'ja');
  assert.equal(normalizeDemoLocale('ja-JP'), 'ja');
  assert.equal(normalizeDemoLocale('ko'), 'ko');
  assert.equal(normalizeDemoLocale('ko-KR'), 'ko');
  assert.equal(normalizeDemoLocale('es'), 'es');
  assert.equal(normalizeDemoLocale('es-MX'), 'es');
  assert.equal(normalizeDemoLocale('pt'), 'pt-BR');
  assert.equal(normalizeDemoLocale('pt-BR'), 'pt-BR');
  assert.equal(normalizeDemoLocale('pt-PT'), 'pt-BR');
  assert.equal(normalizeDemoLocale('ru'), 'ru');
  assert.equal(normalizeDemoLocale('ru-RU'), 'ru');

  for (const invalid of [undefined, null, '', 'fr', 'de-DE', 'zhx', 'english', '<script>']) {
    assert.equal(normalizeDemoLocale(invalid), null);
  }
});

test('detectDemoLocale applies priority: URL > storage > browser > English fallback', () => {
  assert.equal(
    detectDemoLocale({ urlLang: 'ja', storedLang: 'ko', browser: { languages: ['zh-CN'] } }),
    'ja',
  );
  assert.equal(
    detectDemoLocale({ urlLang: 'fr', storedLang: 'ru', browser: { languages: ['zh-CN'] } }),
    'ru',
  );
  assert.equal(
    detectDemoLocale({ urlLang: null, storedLang: null, browser: { languages: ['fr-FR', 'zh-HK', 'en-US'] } }),
    'zh-TW',
  );
  assert.equal(
    detectDemoLocale({ browser: { languages: ['de-DE', 'fr-FR'] } }),
    'en',
  );
  assert.equal(detectDemoLocale(), 'en');
});

test('all 8 locales have native labels and formatTemplate avoids double substitution', () => {
  assert.equal(DEMO_LOCALES.length, 8);
  for (const code of DEMO_LOCALES) {
    assert.ok(DEMO_LOCALE_LABELS[code].trim().length > 0, code);
  }
  assert.equal(
    formatTemplate('Hello {user}, node {node}', { user: '{node}', node: 2 }),
    'Hello {node}, node 2',
  );
  const tr = createTranslator({
    en: { hi: 'Hi {name}' },
    'zh-CN': { hi: '你好 {name}' },
    'zh-TW': { hi: '你好 {name}' },
    ja: { hi: 'こんにちは {name}' },
    ko: { hi: '안녕 {name}' },
    es: { hi: 'Hola {name}' },
    'pt-BR': { hi: 'Olá {name}' },
    ru: { hi: 'Привет {name}' },
  });
  assert.equal(tr.tFor('ru', 'hi', { name: 'Alice' }), 'Привет Alice');
});

test('withDemoLang preserves existing query params and hash', () => {
  assert.equal(withDemoLang('/demo/', 'ja'), '/demo/?lang=ja');
  assert.equal(withDemoLang('/demos/?foo=1#demos', 'pt-BR'), '/demos/?foo=1&lang=pt-BR#demos');
  assert.equal(
    withDemoLang('http://127.0.0.1:5174/demos/?lang=en', 'ru'),
    'http://127.0.0.1:5174/demos/?lang=ru',
  );
});
