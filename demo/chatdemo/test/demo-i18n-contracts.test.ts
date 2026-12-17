import assert from 'node:assert/strict'
import { existsSync, readdirSync, readFileSync } from 'node:fs'
import path from 'node:path'
import test from 'node:test'
import { fileURLToPath, pathToFileURL } from 'node:url'
import ts from 'typescript'

import * as sharedI18n from '../../shared/i18n.ts'

const CANONICAL_LOCALES = ['en', 'zh-CN', 'zh-TW', 'ja', 'ko', 'es', 'pt-BR', 'ru'] as const
type CanonicalLocale = (typeof CANONICAL_LOCALES)[number]

const NON_CJK_LOCALES = new Set<string>(['en', 'es', 'pt-BR', 'ru'])
const HAN_RE = /\p{Script=Han}/u
const PLACEHOLDER_RE = /\{[a-zA-Z0-9_]+\}/g

const demoRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../..')

function sortedPlaceholders(value: string): string[] {
  return [...(value.match(PLACEHOLDER_RE) ?? [])].sort()
}

function assertCatalogParity(
  label: string,
  catalog: Record<string, Record<string, unknown>>,
) {
  for (const locale of CANONICAL_LOCALES) {
    assert.ok(
      catalog[locale] && typeof catalog[locale] === 'object',
      `${label}: missing locale "${locale}"`,
    )
  }

  const enDict = catalog.en
  const enKeys = Object.keys(enDict).sort()
  assert.ok(enKeys.length > 0, `${label}: empty en dictionary`)

  const failures: string[] = []
  for (const locale of CANONICAL_LOCALES) {
    const dict = catalog[locale]
    const keys = Object.keys(dict).sort()
    const keySet = new Set(keys)
    const enKeySet = new Set(enKeys)

    for (const key of enKeys) {
      if (!keySet.has(key)) failures.push(`${label}[${locale}]: missing key "${key}"`)
    }
    for (const key of keys) {
      if (!enKeySet.has(key)) failures.push(`${label}[${locale}]: extra key "${key}"`)
    }

    for (const key of enKeys) {
      if (!keySet.has(key)) continue
      const val = dict[key]
      const enVal = enDict[key]
      if (typeof enVal !== 'string') {
        // Non-string structured entries must preserve matching type across locales.
        if (typeof val !== typeof enVal) {
          failures.push(`${label}[${locale}].${key}: type ${typeof val} != en ${typeof enVal}`)
        }
        continue
      }
      if (typeof val !== 'string' || val.trim().length === 0) {
        failures.push(`${label}[${locale}].${key}: must be a non-empty string`)
        continue
      }
      const actualVars = sortedPlaceholders(val)
      const expectedVars = sortedPlaceholders(enVal)
      if (actualVars.join(',') !== expectedVars.join(',')) {
        failures.push(
          `${label}[${locale}].${key}: placeholders [${actualVars.join(', ')}] != en [${expectedVars.join(', ')}]`,
        )
      }
      if (NON_CJK_LOCALES.has(locale) && HAN_RE.test(val)) {
        failures.push(`${label}[${locale}].${key}: unexpected Han character in "${val.slice(0, 80)}"`)
      }
    }
  }

  assert.deepEqual(
    failures.slice(0, 20),
    [],
    `${label}: found ${failures.length} i18n drift issue(s)`,
  )
}

function loadDemoUiCatalog(demoDir: string): Record<string, Record<string, unknown>> {
  const filePath = path.join(demoRoot, demoDir, 'src', 'i18n.ts')
  const source = readFileSync(filePath, 'utf8')
  const { outputText } = ts.transpileModule(source, {
    fileName: filePath,
    compilerOptions: {
      module: ts.ModuleKind.CommonJS,
      target: ts.ScriptTarget.ES2022,
      esModuleInterop: true,
    },
  })

  let capturedCatalog: Record<string, Record<string, unknown>> | null = null
  const customRequire = (specifier: string) => {
    if (specifier === '../../shared/i18n' || specifier === '../../shared/i18n.ts') {
      return {
        ...sharedI18n,
        createTranslator(catalog: Record<CanonicalLocale, Record<string, string>>) {
          capturedCatalog = catalog as Record<string, Record<string, unknown>>
          return sharedI18n.createTranslator(catalog)
        },
      }
    }
    throw new Error(`Unexpected import "${specifier}" in ${demoDir}/src/i18n.ts`)
  }

  const moduleObj = { exports: {} as Record<string, unknown> }
  const runner = new Function('require', 'module', 'exports', outputText)
  runner(customRequire, moduleObj, moduleObj.exports)

  assert.ok(capturedCatalog, `${demoDir}/src/i18n.ts did not pass a catalog to createTranslator(...)`)
  return capturedCatalog
}

test('demo/shared/i18n.ts exposes all 8 canonical locales with native labels', () => {
  assert.deepEqual([...sharedI18n.DEMO_LOCALES], [...CANONICAL_LOCALES])
  for (const locale of CANONICAL_LOCALES) {
    assert.ok(sharedI18n.DEMO_LOCALE_LABELS[locale]?.trim().length > 0, `missing label for ${locale}`)
  }
})

test('demo/home/i18n.js covers all 8 locales with full translation parity', async () => {
  const homeMod = await import(pathToFileURL(path.join(demoRoot, 'home', 'i18n.js')).href)
  assert.deepEqual([...homeMod.DEMO_LOCALES], [...CANONICAL_LOCALES])
  for (const locale of CANONICAL_LOCALES) {
    assert.ok(homeMod.DEMO_LOCALE_LABELS[locale]?.trim().length > 0, `home label missing for ${locale}`)
  }
  assertCatalogParity('demo/home/i18n.js', homeMod.TRANSLATIONS)
})

test('every demo/*demo UI catalog covers all 8 locales with exact key and placeholder parity', () => {
  const demoDirs = readdirSync(demoRoot, { withFileTypes: true })
    .filter((entry) => entry.isDirectory() && entry.name.endsWith('demo'))
    .map((entry) => entry.name)
    .sort()

  assert.ok(demoDirs.length >= 15, `expected at least 15 demos, found ${demoDirs.length}`)

  for (const demoDir of demoDirs) {
    const uiI18nPath = path.join(demoRoot, demoDir, 'src', 'i18n.ts')
    assert.ok(existsSync(uiI18nPath), `missing UI i18n module: demo/${demoDir}/src/i18n.ts`)
    if (demoDir === 'chatdemo') {
      // chatdemo's standalone src/i18n.ts is validated directly in demo/chatdemo/test/i18n.test.ts.
      continue
    }
    const catalog = loadDemoUiCatalog(demoDir)
    assertCatalogParity(`demo/${demoDir}/src/i18n.ts`, catalog)
  }
})

test('every demo/*demo backend i18n.mjs normalizes all 8 locales and maintains MESSAGES parity', async () => {
  const demoDirs = readdirSync(demoRoot, { withFileTypes: true })
    .filter((entry) => entry.isDirectory() && entry.name.endsWith('demo'))
    .map((entry) => entry.name)
    .sort()

  const backendDirs = demoDirs.filter((dir) => existsSync(path.join(demoRoot, dir, 'i18n.mjs')))
  assert.ok(backendDirs.length >= 14, `expected at least 14 demo backends, found ${backendDirs.length}`)

  for (const demoDir of backendDirs) {
    const mod = await import(pathToFileURL(path.join(demoRoot, demoDir, 'i18n.mjs')).href)
    assert.equal(typeof mod.normalizeLocale, 'function', `demo/${demoDir}/i18n.mjs missing normalizeLocale`)
    assert.equal(typeof mod.resolveLocale, 'function', `demo/${demoDir}/i18n.mjs missing resolveLocale`)

    for (const locale of CANONICAL_LOCALES) {
      assert.equal(mod.normalizeLocale(locale), locale, `demo/${demoDir}/i18n.mjs normalizeLocale(${locale})`)
    }
    assert.equal(mod.normalizeLocale('zh'), 'zh-CN', `demo/${demoDir}/i18n.mjs alias zh`)
    assert.equal(mod.normalizeLocale('zh-HK'), 'zh-TW', `demo/${demoDir}/i18n.mjs alias zh-HK`)
    assert.equal(mod.normalizeLocale('pt'), 'pt-BR', `demo/${demoDir}/i18n.mjs alias pt`)
    assert.equal(mod.normalizeLocale('ru-RU'), 'ru', `demo/${demoDir}/i18n.mjs alias ru-RU`)
    assert.equal(mod.normalizeLocale('fr-FR'), null, `demo/${demoDir}/i18n.mjs unsupported fr-FR`)

    assert.ok(mod.MESSAGES && typeof mod.MESSAGES === 'object', `demo/${demoDir}/i18n.mjs must export MESSAGES`)
    assertCatalogParity(`demo/${demoDir}/i18n.mjs`, mod.MESSAGES)
  }
})
