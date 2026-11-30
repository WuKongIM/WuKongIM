import { useIntl } from "react-intl"

import { DocumentTitle } from "@/app/document-title"
import { LocaleSwitcher } from "@/components/i18n/locale-switcher"
import { Button } from "@/components/ui/button"

export function EnableManagerAuthPage() {
  const { formatMessage } = useIntl()
  return (
    <main className="grid min-h-svh place-items-center bg-background p-4 text-foreground">
      <DocumentTitle titleMessageId="auth.setup.title" />
      <section className="w-full max-w-xl rounded-xl border border-border bg-card p-6 sm:p-8">
        <div className="flex items-center justify-between gap-3">
          <span className="text-sm font-semibold">WuKongIM Manager</span>
          <LocaleSwitcher />
        </div>
        <h1 className="mt-6 text-2xl font-semibold">{formatMessage({ id: "auth.setup.title" })}</h1>
        <p className="mt-3 text-sm text-muted-foreground">{formatMessage({ id: "auth.setup.description" })}</p>
        <ol className="my-5 list-decimal space-y-3 pl-5 text-sm leading-6">
          <li>{formatMessage({ id: "auth.setup.config" }, {
            file: <code>wukongim.toml</code>, section: <code>[manager]</code>, setting: <code>auth_on = true</code>,
          })}</li>
          <li>{formatMessage({ id: "auth.setup.credentials" }, {
            secret: <code>jwt_secret</code>, users: <code>users</code>,
          })}</li>
          <li>{formatMessage({ id: "auth.setup.restart" })}</li>
        </ol>
        <Button onClick={() => window.location.reload()}>{formatMessage({ id: "auth.setup.retry" })}</Button>
      </section>
    </main>
  )
}
