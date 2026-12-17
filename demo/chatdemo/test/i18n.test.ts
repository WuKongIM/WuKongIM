import assert from 'node:assert/strict'
import test from 'node:test'

import {
  LOCALE_LABELS,
  LOCALE_STORAGE_KEY,
  SUPPORTED_LOCALES,
  detectLocale,
  formatConversationTime,
  getLocale,
  messages,
  normalizeLocale,
  onLocaleChange,
  setLocale,
  setLocaleTracker,
  t,
  translate,
  type Locale,
} from '../src/i18n.ts'

test('supported locales and labels cover all 8 canonical languages', () => {
  assert.deepEqual([...SUPPORTED_LOCALES], ['en', 'zh-CN', 'zh-TW', 'ja', 'ko', 'es', 'pt-BR', 'ru'])
  assert.equal(LOCALE_STORAGE_KEY, 'wk-demo-lang')
  for (const locale of SUPPORTED_LOCALES) {
    assert.ok(LOCALE_LABELS[locale].trim(), locale)
  }
})

test('normalizeLocale resolves aliases and regional tags accurately', () => {
  for (const tag of ['zh', 'zh-CN', 'zh-SG', 'zh-Hans', 'zh-Hans-CN', 'ZH_cn']) {
    assert.equal(normalizeLocale(tag), 'zh-CN', tag)
  }
  for (const tag of ['zh-TW', 'zh-HK', 'zh-MO', 'zh-Hant', 'zh-Hant-TW', 'zh_HK']) {
    assert.equal(normalizeLocale(tag), 'zh-TW', tag)
  }
  for (const tag of ['en', 'en-US', 'en-GB', 'EN_us']) {
    assert.equal(normalizeLocale(tag), 'en', tag)
  }
  for (const tag of ['ja', 'ja-JP', 'JA_jp']) {
    assert.equal(normalizeLocale(tag), 'ja', tag)
  }
  for (const tag of ['ko', 'ko-KR']) {
    assert.equal(normalizeLocale(tag), 'ko', tag)
  }
  for (const tag of ['es', 'es-ES', 'es-MX', 'es-419']) {
    assert.equal(normalizeLocale(tag), 'es', tag)
  }
  for (const tag of ['pt', 'pt-BR', 'pt-PT']) {
    assert.equal(normalizeLocale(tag), 'pt-BR', tag)
  }
  for (const tag of ['ru', 'ru-RU']) {
    assert.equal(normalizeLocale(tag), 'ru', tag)
  }
  for (const invalid of [undefined, null, '', 'fr', 'de-DE', 'zhx', 'english', '<script>']) {
    assert.equal(normalizeLocale(invalid), null, String(invalid))
  }
})

test('detectLocale applies URL > storage > browser > English priority', () => {
  assert.equal(detectLocale({ languages: ['zh-CN', 'en-US'] }, 'en', 'ja'), 'en')
  assert.equal(detectLocale({ languages: ['en-US', 'zh-CN'] }, 'zh', 'ko'), 'zh-CN')
  assert.equal(detectLocale({ languages: ['en-US'] }, 'zh-HK', 'ja'), 'zh-TW')
  assert.equal(detectLocale(undefined, 'pt', 'ru'), 'pt-BR')

  // Invalid or missing URL override falls back to stored preference.
  for (const invalidUrl of [undefined, null, '', 'fr', '<script>']) {
    assert.equal(detectLocale({ languages: ['en-US'] }, invalidUrl, 'ja'), 'ja')
    assert.equal(detectLocale({ languages: ['en-US'] }, invalidUrl, 'zh-Hant'), 'zh-TW')
    assert.equal(detectLocale({ languages: ['en-US'] }, invalidUrl, 'pt'), 'pt-BR')
  }

  // Invalid or missing URL and storage fall back to browser preferences.
  for (const invalid of [undefined, null, '', 'fr', '<script>']) {
    assert.equal(detectLocale({ languages: ['zh-CN'] }, invalid, invalid), 'zh-CN')
    assert.equal(detectLocale({ languages: ['zh-TW'] }, invalid, invalid), 'zh-TW')
    assert.equal(detectLocale({ languages: ['ja-JP'] }, invalid, invalid), 'ja')
    assert.equal(detectLocale({ languages: ['ko-KR'] }, invalid, invalid), 'ko')
    assert.equal(detectLocale({ languages: ['es-ES'] }, invalid, invalid), 'es')
    assert.equal(detectLocale({ languages: ['pt-PT'] }, invalid, invalid), 'pt-BR')
    assert.equal(detectLocale({ languages: ['ru-RU'] }, invalid, invalid), 'ru')
    assert.equal(detectLocale({ languages: ['en-US'] }, invalid, invalid), 'en')
  }
})

test('browser preferences select the first supported language and fall back to English', () => {
  assert.equal(detectLocale({ languages: ['fr-FR', 'zh-CN', 'en-US'] }), 'zh-CN')
  assert.equal(detectLocale({ languages: ['fr-FR', 'zh-HK', 'zh-CN'] }), 'zh-TW')
  assert.equal(detectLocale({ languages: ['en-US'], language: 'zh-CN' }), 'en')
  assert.equal(detectLocale({ language: 'zh-CN' }), 'zh-CN')
  assert.equal(detectLocale({ languages: [], language: 'zh-TW' }), 'zh-TW')
  assert.equal(detectLocale({ languages: ['fr-FR', 'de-DE'] }), 'en')
  assert.equal(detectLocale({ languages: ['zhx', 'english', ''] }), 'en')
  assert.equal(detectLocale({}), 'en')
  assert.equal(detectLocale(), 'en')
})

test('all 8 catalogs contain identical keys, nonempty values, matching placeholders, and clean scripts', () => {
  const baseKeys = Object.keys(messages.en).sort()
  const nonCJKLocales: Locale[] = ['en', 'es', 'pt-BR', 'ru']

  for (const locale of SUPPORTED_LOCALES) {
    assert.deepEqual(Object.keys(messages[locale]).sort(), baseKeys, locale)
    for (const key of baseKeys as (keyof typeof messages.en)[]) {
      const enVal = messages.en[key]
      const val = messages[locale][key]
      assert.ok(val.trim(), `${locale}.${key}`)
      assert.deepEqual(
        val.match(/\{\w+\}/g)?.sort(),
        enVal.match(/\{\w+\}/g)?.sort(),
        `${locale}.${key} placeholders`,
      )
      if (nonCJKLocales.includes(locale)) {
        assert.doesNotMatch(val, /\p{Script=Han}/u, `${locale}.${key} contains Han characters`)
      }
    }
  }
})

test('translation preserves interpolated user content and numeric values', () => {
  assert.equal(translate('zh-CN', 'connectedNode', { uid: 'alice', node: 0 }), 'alice(连接成功-节点:0)')
  assert.equal(translate('zh-TW', 'connectedNode', { uid: 'alice', node: 0 }), 'alice（已連線 - 節點：0）')
  assert.equal(translate('en', 'connectedNode', { uid: '用户{node}', node: 2 }), '用户{node} (Connected - Node: 2)')
  assert.equal(translate('en', 'orderQuantity', { count: 1 }), 'Quantity: 1')
  assert.equal(translate('zh-CN', 'orderQuantity', { count: 2 }), '共2件')
  assert.equal(translate('ja', 'threadReplyCount', { count: 3 }), '3 件の返信')
  assert.equal(translate('ko', 'threadReplyCount', { count: 3 }), '답글 3개')
  assert.equal(translate('es', 'threadReplyCount', { count: 3 }), '3 respuestas')
  assert.equal(translate('pt-BR', 'threadReplyCount', { count: 3 }), '3 respostas')
  assert.equal(translate('ru', 'threadReplyCount', { count: 3 }), 'Ответов: 3')
})

test('setLocale notifies listeners, invokes tracker hook, and updates t() output', () => {
  const previous = getLocale()
  let trackedReads = 0
  const events: Locale[] = []
  setLocaleTracker(() => { trackedReads++ })
  const unsubscribe = onLocaleChange((next) => { events.push(next) })
  try {
    setLocale('en')
    events.length = 0
    trackedReads = 0
    assert.equal(t('send'), 'Send')
    assert.ok(trackedReads > 0)

    setLocale('ja')
    assert.equal(getLocale(), 'ja')
    assert.equal(t('send'), '送信')
    assert.deepEqual(events, ['ja'])

    setLocale('ru')
    assert.equal(t('send'), 'Отправить')
    assert.deepEqual(events, ['ja', 'ru'])
  } finally {
    unsubscribe()
    setLocaleTracker(null)
    setLocale(previous)
  }
})

test('conversation times localize relative labels across calendar boundaries in all 8 locales', () => {
  const now = new Date(2026, 0, 1, 0, 10)
  const timestamp = (year: number, month: number, day: number, hour: number, minute: number) =>
    new Date(year, month - 1, day, hour, minute).getTime()

  // Exact existing expectations for en and zh-CN
  assert.equal(formatConversationTime(now.getTime() - 30_000, 'en', now), 'Just now')
  assert.equal(formatConversationTime(now.getTime() - 30_000, 'zh-CN', now), '刚刚')
  assert.equal(formatConversationTime(timestamp(2026, 1, 1, 0, 5), 'en', now), '00:05')
  assert.equal(formatConversationTime(timestamp(2025, 12, 31, 23, 30), 'en', now), 'Yesterday 23:30')
  assert.equal(formatConversationTime(timestamp(2025, 12, 31, 23, 30), 'zh-CN', now), '昨天 23:30')
  assert.equal(formatConversationTime(timestamp(2025, 12, 30, 10, 0), 'en', now), '2 days ago 10:00')
  assert.equal(formatConversationTime(timestamp(2025, 12, 30, 10, 0), 'zh-CN', now), '前天 10:00')
  assert.equal(formatConversationTime(timestamp(2025, 12, 29, 10, 0), 'en', now), 'Monday 10:00')
  assert.equal(formatConversationTime(timestamp(2025, 12, 29, 10, 0), 'zh-CN', now), '星期一 10:00')
  assert.equal(formatConversationTime(timestamp(2025, 10, 10, 10, 0), 'en', now), '10/10/2025 10:00')
  assert.equal(formatConversationTime(timestamp(2025, 10, 10, 10, 0), 'zh-CN', now), '2025/10/10 10:00')

  // All 8 locales produce non-empty localized relative & absolute labels
  for (const locale of SUPPORTED_LOCALES) {
    assert.equal(formatConversationTime(now.getTime() - 30_000, locale, now), messages[locale].justNow, `${locale} justNow`)
    assert.equal(formatConversationTime(timestamp(2026, 1, 1, 0, 5), locale, now), '00:05', `${locale} today`)
    assert.equal(formatConversationTime(timestamp(2025, 12, 31, 23, 30), locale, now), `${messages[locale].yesterday} 23:30`, `${locale} yesterday`)
    assert.equal(formatConversationTime(timestamp(2025, 12, 30, 10, 0), locale, now), `${messages[locale].dayBeforeYesterday} 10:00`, `${locale} 2 days ago`)
    assert.match(formatConversationTime(timestamp(2025, 12, 29, 10, 0), locale, now), / 10:00$/, `${locale} weekday`)
    assert.match(formatConversationTime(timestamp(2025, 10, 10, 10, 0), locale, now), /2025.* 10:00$/, `${locale} date`)
  }
})
