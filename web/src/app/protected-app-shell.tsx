import { AppShell } from "@/app/layout/app-shell"
import { ManagerRoute } from "@/auth/protected-route"

export function ProtectedAppShell() {
  return (
    <ManagerRoute>
      <AppShell />
    </ManagerRoute>
  )
}
