import type { AppLocale } from "@/i18n/types"

export const SUPPORTED_LOCALES = [
  "en",
  "zh-CN",
  "zh-TW",
  "ja",
  "ko",
  "es",
  "pt-BR",
  "ru",
] as const satisfies readonly AppLocale[]

export const DEFAULT_LOCALE: AppLocale = "en"

export const LOCALE_STORAGE_KEY = "wukongim_manager_locale"

export const LOCALE_LABELS: Record<AppLocale, string> = {
  en: "English",
  "zh-CN": "简体中文",
  "zh-TW": "繁體中文",
  ja: "日本語",
  ko: "한국어",
  es: "Español",
  "pt-BR": "Português",
  ru: "Русский",
}
