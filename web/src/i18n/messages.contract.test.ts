import { readdirSync, readFileSync } from "node:fs"
import path from "node:path"
import { fileURLToPath } from "node:url"

import {
  isArgumentElement,
  isDateElement,
  isNumberElement,
  isPluralElement,
  isSelectElement,
  isTagElement,
  isTimeElement,
  parse,
  type MessageFormatElement,
} from "@formatjs/icu-messageformat-parser"
import { describe, expect, it } from "vitest"

import { LOCALE_LABELS, SUPPORTED_LOCALES } from "@/i18n/constants"
import type { AppLocale } from "@/i18n/types"

const CANONICAL_LOCALES: readonly AppLocale[] = [
  "en",
  "zh-CN",
  "zh-TW",
  "ja",
  "ko",
  "es",
  "pt-BR",
  "ru",
]

const NON_CJK_LOCALES = new Set<AppLocale>(["en", "es", "pt-BR", "ru"])
const HAN_RE = /\p{Script=Han}/u

const messagesDir = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "messages")

function loadCatalog(locale: AppLocale): Record<string, string> {
  const raw = readFileSync(path.join(messagesDir, `${locale}.json`), "utf8")
  const parsed: unknown = JSON.parse(raw)
  if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) {
    throw new Error(`${locale}.json must be a flat string-to-string JSON object`)
  }
  return parsed as Record<string, string>
}

function extractIcuVariables(elements: MessageFormatElement[], out = new Set<string>()): Set<string> {
  for (const element of elements) {
    if (
      isArgumentElement(element)
      || isNumberElement(element)
      || isDateElement(element)
      || isTimeElement(element)
    ) {
      out.add(element.value)
    } else if (isPluralElement(element) || isSelectElement(element)) {
      out.add(element.value)
      for (const option of Object.values(element.options)) {
        extractIcuVariables(option.value, out)
      }
    } else if (isTagElement(element)) {
      out.add(`<${element.value}>`)
      extractIcuVariables(element.children, out)
    }
  }
  return out
}

function sortedVariables(message: string): string[] {
  return [...extractIcuVariables(parse(message))].sort()
}

describe("Manager i18n locale catalog contracts", () => {
  it("declares all 8 canonical locales with native labels and no orphaned JSON catalogs", () => {
    expect(SUPPORTED_LOCALES).toEqual(CANONICAL_LOCALES)

    for (const locale of CANONICAL_LOCALES) {
      expect(LOCALE_LABELS[locale]?.trim().length, `missing label for ${locale}`).toBeGreaterThan(0)
    }

    const diskJsonFiles = readdirSync(messagesDir)
      .filter((entry) => entry.endsWith(".json"))
      .sort()
    const expectedJsonFiles = CANONICAL_LOCALES.map((locale) => `${locale}.json`).sort()
    expect(diskJsonFiles).toEqual(expectedJsonFiles)
  })

  it("enforces key parity, non-empty values, valid ICU syntax, placeholder parity, and clean non-CJK scripts", () => {
    const enCatalog = loadCatalog("en")
    const enKeys = Object.keys(enCatalog).sort()
    expect(enKeys.length).toBeGreaterThan(0)

    const enVariables = new Map<string, string[]>()
    for (const key of enKeys) {
      const value = enCatalog[key]
      expect(typeof value, `en.${key} must be a string`).toBe("string")
      expect(value.trim().length, `en.${key} must not be empty`).toBeGreaterThan(0)
      enVariables.set(key, sortedVariables(value))
    }

    const failures: string[] = []
    for (const locale of CANONICAL_LOCALES) {
      const catalog = loadCatalog(locale)
      const localeKeys = Object.keys(catalog).sort()
      const localeKeySet = new Set(localeKeys)
      const enKeySet = new Set(enKeys)

      for (const key of enKeys) {
        if (!localeKeySet.has(key)) {
          failures.push(`${locale}: missing key "${key}"`)
        }
      }
      for (const key of localeKeys) {
        if (!enKeySet.has(key)) {
          failures.push(`${locale}: extra key "${key}"`)
        }
      }

      for (const key of enKeys) {
        if (!localeKeySet.has(key)) continue
        const value = catalog[key]
        if (typeof value !== "string" || value.trim().length === 0) {
          failures.push(`${locale}.${key}: must be a non-empty string`)
          continue
        }

        try {
          const actualVars = sortedVariables(value)
          const expectedVars = enVariables.get(key) ?? []
          if (actualVars.join(",") !== expectedVars.join(",")) {
            failures.push(
              `${locale}.${key}: ICU variables [${actualVars.join(", ")}] != en [${expectedVars.join(", ")}]`,
            )
          }
        } catch (error) {
          failures.push(`${locale}.${key}: invalid ICU syntax: ${String(error)}`)
        }

        if (NON_CJK_LOCALES.has(locale) && HAN_RE.test(value)) {
          failures.push(`${locale}.${key}: unexpected Han character in "${value.slice(0, 80)}"`)
        }
      }
    }

    expect(failures.slice(0, 25), `found ${failures.length} catalog drift error(s)`).toEqual([])
  })
})
