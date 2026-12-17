import "@testing-library/jest-dom/vitest"

import { SUPPORTED_LOCALES } from "@/i18n/constants"
import { loadMessages } from "@/i18n/load-messages"

// Components render synchronously in tests, as the entry preloads in production.
await Promise.all(SUPPORTED_LOCALES.map((locale) => loadMessages(locale)))

class TestResizeObserver implements ResizeObserver {
  disconnect() {}
  observe() {}
  unobserve() {}
}

globalThis.ResizeObserver ??= TestResizeObserver
