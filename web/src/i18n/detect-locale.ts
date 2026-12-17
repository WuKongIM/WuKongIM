import { DEFAULT_LOCALE, LOCALE_STORAGE_KEY } from "@/i18n/constants"
import type { AppLocale } from "@/i18n/types"

const VALID_TAG_RE = /^[a-z]{2,3}(?:-[a-z0-9]{2,8})*$/

export function matchSupportedLocale(input: string | null | undefined): AppLocale | null {
  const cleaned = (input ?? "").trim().toLowerCase().replace(/_/g, "-")
  if (!cleaned || !VALID_TAG_RE.test(cleaned)) {
    return null
  }
  const parts = cleaned.split("-")
  const primary = parts[0]

  if (primary === "zh") {
    if (
      parts.includes("hant") ||
      parts.includes("tw") ||
      parts.includes("hk") ||
      parts.includes("mo")
    ) {
      return "zh-TW"
    }
    return "zh-CN"
  }
  if (primary === "en") return "en"
  if (primary === "ja") return "ja"
  if (primary === "ko") return "ko"
  if (primary === "es") return "es"
  if (primary === "pt") return "pt-BR"
  if (primary === "ru") return "ru"
  return null
}

export function normalizeLocale(input: string | null | undefined): AppLocale {
  return matchSupportedLocale(input) ?? DEFAULT_LOCALE
}

export function detectInitialLocale(): AppLocale {
  if (typeof window === "undefined") {
    return DEFAULT_LOCALE
  }

  const urlLang = new URLSearchParams(window.location.search).get("lang")
  const matchedUrl = matchSupportedLocale(urlLang)
  if (matchedUrl) {
    try {
      window.localStorage.setItem(LOCALE_STORAGE_KEY, matchedUrl)
    } catch {
      // Ignore restricted storage environments.
    }
    return matchedUrl
  }

  const storedLocale = window.localStorage.getItem(LOCALE_STORAGE_KEY)
  if (storedLocale) {
    return normalizeLocale(storedLocale)
  }

  const browserLanguages = [
    ...(window.navigator.languages ?? []),
    window.navigator.language ?? "",
  ]
  for (const tag of browserLanguages) {
    const matched = matchSupportedLocale(tag)
    if (matched) {
      return matched
    }
  }

  return DEFAULT_LOCALE
}
