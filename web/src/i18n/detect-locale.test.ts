import { beforeEach, describe, expect, it } from "vitest"

import { DEFAULT_LOCALE, LOCALE_STORAGE_KEY } from "@/i18n/constants"
import { detectInitialLocale, normalizeLocale } from "@/i18n/detect-locale"

function setNavigatorLanguages(language: string, languages: readonly string[] = [language]) {
  Object.defineProperty(window.navigator, "language", {
    value: language,
    configurable: true,
  })
  Object.defineProperty(window.navigator, "languages", {
    value: languages,
    configurable: true,
  })
}

describe("normalizeLocale", () => {
  it("maps simplified Chinese variants to zh-CN", () => {
    expect(normalizeLocale("zh")).toBe("zh-CN")
    expect(normalizeLocale("zh-CN")).toBe("zh-CN")
    expect(normalizeLocale("zh-Hans-CN")).toBe("zh-CN")
    expect(normalizeLocale("zh-SG")).toBe("zh-CN")
  })

  it("maps traditional Chinese variants to zh-TW", () => {
    expect(normalizeLocale("zh-TW")).toBe("zh-TW")
    expect(normalizeLocale("zh-HK")).toBe("zh-TW")
    expect(normalizeLocale("zh-MO")).toBe("zh-TW")
    expect(normalizeLocale("zh-Hant")).toBe("zh-TW")
    expect(normalizeLocale("zh-Hant-TW")).toBe("zh-TW")
  })

  it("maps all other supported languages and regional tags", () => {
    expect(normalizeLocale("en")).toBe("en")
    expect(normalizeLocale("en-US")).toBe("en")
    expect(normalizeLocale("ja")).toBe("ja")
    expect(normalizeLocale("ja-JP")).toBe("ja")
    expect(normalizeLocale("ko")).toBe("ko")
    expect(normalizeLocale("ko-KR")).toBe("ko")
    expect(normalizeLocale("es")).toBe("es")
    expect(normalizeLocale("es-MX")).toBe("es")
    expect(normalizeLocale("pt")).toBe("pt-BR")
    expect(normalizeLocale("pt-BR")).toBe("pt-BR")
    expect(normalizeLocale("ru")).toBe("ru")
    expect(normalizeLocale("ru-RU")).toBe("ru")
  })

  it("falls back to the default locale for unsupported values", () => {
    expect(normalizeLocale("fr-FR")).toBe(DEFAULT_LOCALE)
    expect(normalizeLocale("<script>")).toBe(DEFAULT_LOCALE)
    expect(normalizeLocale(undefined)).toBe(DEFAULT_LOCALE)
  })
})

describe("detectInitialLocale", () => {
  beforeEach(() => {
    localStorage.clear()
    window.history.replaceState(null, "", "/")
    setNavigatorLanguages("en-US")
  })

  it("prefers URL ?lang= over stored and browser locales and persists it", () => {
    localStorage.setItem(LOCALE_STORAGE_KEY, "zh-CN")
    setNavigatorLanguages("en-US")
    window.history.replaceState(null, "", "/?lang=ja")

    expect(detectInitialLocale()).toBe("ja")
    expect(localStorage.getItem(LOCALE_STORAGE_KEY)).toBe("ja")

    window.history.replaceState(null, "", "/cluster/monitor")
    expect(detectInitialLocale()).toBe("ja")
  })

  it("prefers the persisted locale over the browser language", () => {
    localStorage.setItem(LOCALE_STORAGE_KEY, "zh-CN")
    setNavigatorLanguages("en-US")

    expect(detectInitialLocale()).toBe("zh-CN")
  })

  it("selects the first supported browser language", () => {
    setNavigatorLanguages("fr-FR", ["fr-FR", "zh-HK", "en-US"])

    expect(detectInitialLocale()).toBe("zh-TW")
  })

  it("maps zh browser variants to zh-CN", () => {
    setNavigatorLanguages("zh-Hans-CN")

    expect(detectInitialLocale()).toBe("zh-CN")
  })

  it("falls back to the default locale for unsupported browser languages", () => {
    setNavigatorLanguages("fr-FR")

    expect(detectInitialLocale()).toBe(DEFAULT_LOCALE)
  })

  it("normalizes unsupported stored values back to the default locale", () => {
    localStorage.setItem(LOCALE_STORAGE_KEY, "fr")

    expect(detectInitialLocale()).toBe(DEFAULT_LOCALE)
  })
})
