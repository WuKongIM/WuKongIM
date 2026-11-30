import type { ReactNode } from "react"
import { Navigate, useLoaderData } from "react-router-dom"

import { useAuthStore } from "@/auth/auth-store"
import { defaultAppPath } from "@/lib/navigation"
import { EnableManagerAuthPage } from "@/pages/login/enable-manager-auth-page"

export function ManagerRoute({ children, login = false }: { children: ReactNode; login?: boolean }) {
  const authEnabled = useLoaderData<boolean>()
  const isHydrated = useAuthStore((state) => state.isHydrated)
  const status = useAuthStore((state) => state.status)

  if (!authEnabled) return <EnableManagerAuthPage />
  if (!isHydrated) return null
  if (login && status === "authenticated") return <Navigate replace to={defaultAppPath} />
  if (!login && status !== "authenticated") return <Navigate replace to="/login" />

  return <>{children}</>
}
