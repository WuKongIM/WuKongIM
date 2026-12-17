import { ChevronDown, Globe } from "lucide-react"
import { useIntl } from "react-intl"

import { LOCALE_LABELS, SUPPORTED_LOCALES } from "@/i18n/constants"
import type { AppLocale } from "@/i18n/types"
import { useLocale } from "@/i18n/use-locale"

export function LocaleSwitcher() {
  const intl = useIntl()
  const { locale, setLocale } = useLocale()

  return (
    <div className="relative inline-flex items-center">
      <Globe
        aria-hidden
        className="pointer-events-none absolute left-2.5 size-3.5 text-muted-foreground"
      />
      <select
        aria-label={intl.formatMessage({ id: "locale.switcher" })}
        className="h-8 max-w-[144px] cursor-pointer appearance-none rounded-md border border-input bg-background py-1 pr-7 pl-8 text-xs font-medium text-foreground shadow-xs transition-colors hover:bg-accent hover:text-accent-foreground focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/50 focus-visible:outline-none dark:bg-input/30 dark:hover:bg-input/50"
        data-testid="locale-switcher-select"
        onChange={(event) => setLocale(event.target.value as AppLocale)}
        value={locale}
      >
        {SUPPORTED_LOCALES.map((code) => (
          <option className="bg-popover text-popover-foreground" key={code} value={code}>
            {LOCALE_LABELS[code]}
          </option>
        ))}
      </select>
      <ChevronDown
        aria-hidden
        className="pointer-events-none absolute right-2 size-3.5 text-muted-foreground"
      />
    </div>
  )
}
