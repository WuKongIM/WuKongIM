import enUrl from "@/i18n/messages/en.json?url"
import esUrl from "@/i18n/messages/es.json?url"
import jaUrl from "@/i18n/messages/ja.json?url"
import koUrl from "@/i18n/messages/ko.json?url"
import ptBRUrl from "@/i18n/messages/pt-BR.json?url"
import ruUrl from "@/i18n/messages/ru.json?url"
import zhCNUrl from "@/i18n/messages/zh-CN.json?url"
import zhTWUrl from "@/i18n/messages/zh-TW.json?url"
import type { AppLocale, AppMessages } from "@/i18n/types"

// Each catalog is emitted as an immutable static JSON asset so adding locales
// keeps JS bundle size and chunk counts low; a page fetches only its active
// locale (plus any locale selected later via the switcher).
const catalogUrls: Record<AppLocale, string> = {
  en: enUrl,
  "zh-CN": zhCNUrl,
  "zh-TW": zhTWUrl,
  ja: jaUrl,
  ko: koUrl,
  es: esUrl,
  "pt-BR": ptBRUrl,
  ru: ruUrl,
}

async function fetchCatalog(locale: AppLocale): Promise<AppMessages> {
  if (import.meta.env.MODE === "test") {
    switch (locale) {
      case "en":
        return (await import("@/i18n/messages/en.json")).default
      case "zh-CN":
        return (await import("@/i18n/messages/zh-CN.json")).default
      case "zh-TW":
        return (await import("@/i18n/messages/zh-TW.json")).default
      case "ja":
        return (await import("@/i18n/messages/ja.json")).default
      case "ko":
        return (await import("@/i18n/messages/ko.json")).default
      case "es":
        return (await import("@/i18n/messages/es.json")).default
      case "pt-BR":
        return (await import("@/i18n/messages/pt-BR.json")).default
      case "ru":
        return (await import("@/i18n/messages/ru.json")).default
    }
  }

  const response = await fetch(catalogUrls[locale], {
    headers: { Accept: "application/json" },
  })
  if (!response.ok) {
    throw new Error(`load ${locale} messages: HTTP ${response.status}`)
  }
  return (await response.json()) as AppMessages
}

const loaded = new Map<AppLocale, AppMessages>()
const pending = new Map<AppLocale, Promise<AppMessages>>()

// getLoadedMessages returns a catalog already in memory, for synchronous render.
export function getLoadedMessages(locale: AppLocale): AppMessages | undefined {
  return loaded.get(locale)
}

// loadMessages fetches one catalog at most once at a time; a failed load is
// forgotten so a later call retries it.
export function loadMessages(locale: AppLocale): Promise<AppMessages> {
  const ready = loaded.get(locale)
  if (ready) {
    return Promise.resolve(ready)
  }
  const inFlight = pending.get(locale)
  if (inFlight) {
    return inFlight
  }
  const request = fetchCatalog(locale).then(
    (messages) => {
      loaded.set(locale, messages)
      pending.delete(locale)
      return messages
    },
    (error: unknown) => {
      pending.delete(locale)
      throw error
    },
  )
  pending.set(locale, request)
  return request
}
