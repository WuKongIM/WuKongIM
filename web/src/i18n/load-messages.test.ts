import { expect, test } from "vitest"

import { SUPPORTED_LOCALES } from "@/i18n/constants"
import { getLoadedMessages, loadMessages } from "@/i18n/load-messages"

test("loads each catalog once and serves it synchronously afterwards", async () => {
  const [first, concurrent] = await Promise.all([loadMessages("zh-CN"), loadMessages("zh-CN")])

  expect(first).toBe(concurrent)
  expect(first["common.refresh"]).toBe("刷新")
  expect(getLoadedMessages("zh-CN")).toBe(first)
  expect(await loadMessages("zh-CN")).toBe(first)
})

test("all 8 supported locale catalogs have identical keys and non-empty translations", async () => {
  const en = await loadMessages("en")
  const enKeys = Object.keys(en).sort()
  expect(enKeys.length).toBeGreaterThan(2000)

  for (const locale of SUPPORTED_LOCALES) {
    const catalog = await loadMessages(locale)
    expect(Object.keys(catalog).sort(), locale).toEqual(enKeys)
    for (const key of enKeys) {
      expect(catalog[key]?.trim().length, `${locale}:${key}`).toBeGreaterThan(0)
    }
  }
})
