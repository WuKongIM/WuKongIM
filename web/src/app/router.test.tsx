import { render, screen, waitFor } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { RouterProvider, createMemoryRouter } from "react-router-dom"
import { beforeEach, expect, test, vi } from "vitest"

import { AppProviders } from "@/app/providers"
import { createAnonymousAuthState, useAuthStore } from "@/auth/auth-store"
import { routes } from "@/app/router"
import { healthyManagerOverview } from "@/test/manager-fixtures"

const getNodesMock = vi.fn()
const getOverviewMock = vi.fn()
const getApplicationLogSourcesMock = vi.fn()
const getApplicationLogEntriesMock = vi.fn()
const getPermissionsMock = vi.fn()
const getManagerAuthStatusMock = vi.fn()
const getBackupDashboardMock = vi.fn()

vi.mock("@/lib/manager-api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/manager-api")>()
  return {
    ...actual,
    getManagerAuthStatus: (...args: unknown[]) => getManagerAuthStatusMock(...args),
    getNodes: (...args: unknown[]) => getNodesMock(...args),
    getOverview: (...args: unknown[]) => getOverviewMock(...args),
    getApplicationLogSources: (...args: unknown[]) => getApplicationLogSourcesMock(...args),
    getApplicationLogEntries: (...args: unknown[]) => getApplicationLogEntriesMock(...args),
    getPermissions: (...args: unknown[]) => getPermissionsMock(...args),
    getBackupDashboard: (...args: unknown[]) => getBackupDashboardMock(...args),
  }
})

function authenticatedState() {
  return {
    status: "authenticated" as const,
    isHydrated: true,
    username: "admin",
    tokenType: "Bearer",
    accessToken: "token-1",
    expiresAt: "2099-04-22T12:00:00Z",
    permissions: [],
  }
}

beforeEach(() => {
  localStorage.clear()
  getNodesMock.mockReset()
  getOverviewMock.mockReset()
  getApplicationLogSourcesMock.mockReset()
  getApplicationLogEntriesMock.mockReset()
  getManagerAuthStatusMock.mockReset().mockResolvedValue({ auth_enabled: true })
  getPermissionsMock.mockReset()
  getBackupDashboardMock.mockReset()
  getPermissionsMock.mockRejectedValue(new Error("authentication required"))
  getBackupDashboardMock.mockResolvedValue({
    state: {
      revision: 0,
      manager_session_epoch: 0,
    },
    archives: [],
    credentials_configured: false,
  })
  getNodesMock.mockResolvedValue({
    total: 1,
    items: [{
      node_id: 1,
      addr: "127.0.0.1:7000",
      status: "alive",
      last_heartbeat_at: "2026-04-23T08:00:00Z",
      is_local: true,
      capacity_weight: 1,
      controller: { role: "leader" },
      slot_stats: { count: 1, leader_count: 1 },
      channel_runtime: { active_total: 0, active_leader: 0, active_follower: 0, unknown: false },
    }],
  })
  getOverviewMock.mockResolvedValue(healthyManagerOverview(1))
  getApplicationLogSourcesMock.mockResolvedValue({
    node_id: 1,
    sources: [{ name: "app", file: "app.log", available: true, size_bytes: 0 }],
  })
  getApplicationLogEntriesMock.mockResolvedValue({
    node_id: 1,
    source: "app",
    cursor: "",
    rotated: false,
    items: [],
  })
  useAuthStore.setState({ ...createAnonymousAuthState(), isHydrated: true })
})

test("redirects anonymous /dashboard visits to /login", async () => {
  const router = createMemoryRouter(routes, { initialEntries: ["/dashboard"] })

  render(
    <AppProviders>
      <RouterProvider router={router} />
    </AppProviders>,
  )

  expect(await screen.findByRole("heading", { name: /sign in/i })).toBeInTheDocument()
})

test.each(["/", "/login", "/cluster/monitor", "/cluster/backups", "/business/users"])(
  "shows authentication setup without opening the Manager at %s when authentication is off",
  async (path) => {
    getManagerAuthStatusMock.mockResolvedValue({ auth_enabled: false })
    const router = createMemoryRouter(routes, { initialEntries: [path] })

    render(<AppProviders><RouterProvider router={router} /></AppProviders>)

    expect(await screen.findByRole("heading", { name: "Enable Manager authentication" })).toBeInTheDocument()
    expect(screen.getByText(/auth_on = true/)).toBeInTheDocument()
    expect(screen.queryByLabelText("Primary navigation")).not.toBeInTheDocument()
    expect(screen.queryByLabelText("Password")).not.toBeInTheDocument()
    expect(getOverviewMock).not.toHaveBeenCalled()
    expect(getBackupDashboardMock).not.toHaveBeenCalled()
  },
)

test("clears a cached login if the server has disabled authentication", async () => {
  useAuthStore.setState(authenticatedState())
  localStorage.setItem("wukongim_manager_auth", JSON.stringify(authenticatedState()))
  getManagerAuthStatusMock.mockResolvedValue({ auth_enabled: false })
  const router = createMemoryRouter(routes, { initialEntries: ["/cluster/monitor"] })
  render(<AppProviders><RouterProvider router={router} /></AppProviders>)

  expect(await screen.findByRole("heading", { name: "Enable Manager authentication" })).toBeInTheDocument()
  expect(localStorage.getItem("wukongim_manager_auth")).toBeNull()
  expect(getNodesMock).not.toHaveBeenCalled()
})

test("keeps the Manager closed when the authentication status cannot be verified", async () => {
  useAuthStore.setState(authenticatedState())
  getManagerAuthStatusMock.mockRejectedValue(new Error("unreachable"))
  const router = createMemoryRouter(routes, { initialEntries: ["/cluster/backups"] })
  render(<AppProviders><RouterProvider router={router} /></AppProviders>)

  expect(await screen.findByRole("button", { name: /reload/i })).toBeInTheDocument()
  expect(getBackupDashboardMock).not.toHaveBeenCalled()
})

test("redirects authenticated /login visits to the cluster live monitor", async () => {
  useAuthStore.setState(authenticatedState())

  const router = createMemoryRouter(routes, { initialEntries: ["/login"] })

  render(
    <AppProviders>
      <RouterProvider router={router} />
    </AppProviders>,
  )

  expect(await screen.findByRole("heading", { name: "Live Monitor" })).toBeInTheDocument()
  expect(router.state.location.pathname).toBe("/cluster/monitor")
})

test("renders the app shell for authenticated routes", async () => {
  useAuthStore.setState(authenticatedState())

  const router = createMemoryRouter(routes, { initialEntries: ["/cluster/nodes"] })

  render(
    <AppProviders>
      <RouterProvider router={router} />
    </AppProviders>,
  )

  expect(await screen.findByLabelText("Primary navigation")).toBeInTheDocument()
  expect(screen.getByRole("banner")).toBeInTheDocument()
  expect(screen.getByRole("main")).toBeInTheDocument()
  await waitFor(() => {
    expect(document.title).toBe("Nodes · WuKongIM Manager")
  })
})

test("explicit logout redirects without an anonymous permissions probe", async () => {
  useAuthStore.setState(authenticatedState())
  const user = userEvent.setup()
  const router = createMemoryRouter(routes, { initialEntries: ["/cluster/nodes"] })

  render(
    <AppProviders>
      <RouterProvider router={router} />
    </AppProviders>,
  )

  await user.click(await screen.findByRole("button", { name: "Logout" }))

  expect(await screen.findByRole("heading", { name: /sign in/i })).toBeInTheDocument()
  expect(getPermissionsMock).not.toHaveBeenCalled()
})

test("redirects the sample business dashboard route to live business data", async () => {
  useAuthStore.setState(authenticatedState())
  const router = createMemoryRouter(routes, { initialEntries: ["/business/dashboard"] })

  render(
    <AppProviders>
      <RouterProvider router={router} />
    </AppProviders>,
  )

  expect((await screen.findAllByRole("heading", { name: "Connections" })).length).toBeGreaterThan(0)
  expect(router.state.location.pathname).toBe("/business/connections")
  expect(screen.queryByText("UI preview")).not.toBeInTheDocument()
})

test("renders a localized not-found page for unknown manager routes", async () => {
  useAuthStore.setState(authenticatedState())
  const router = createMemoryRouter(routes, { initialEntries: ["/unknown-manager-page"] })

  render(
    <AppProviders>
      <RouterProvider router={router} />
    </AppProviders>,
  )

  expect(await screen.findByRole("heading", { level: 1, name: "Page not found" })).toBeInTheDocument()
  expect(screen.getByRole("link", { name: "Return to live monitor" })).toHaveAttribute("href", "/cluster/monitor")
  await waitFor(() => {
    expect(document.title).toBe("Page not found · WuKongIM Manager")
  })
})

test("renders the shell for redesigned cluster routes", async () => {
  useAuthStore.setState(authenticatedState())
  const router = createMemoryRouter(routes, { initialEntries: ["/cluster/plugins"] })

  render(
    <AppProviders>
      <RouterProvider router={router} />
    </AppProviders>,
  )

  expect(await screen.findByLabelText("Primary navigation")).toBeInTheDocument()
  expect(screen.getByRole("main")).toBeInTheDocument()
})

test.each([
  ["/", "/cluster/monitor"],
  ["/dashboard", "/cluster/monitor"],
  ["/cluster/dashboard", "/cluster/monitor"],
  ["/nodes", "/cluster/nodes"],
  ["/workqueues", "/cluster/workqueues"],
  ["/channel-cluster/unhealthy", "/cluster/channels"],
  ["/network", "/cluster/diagnostics?tab=trace"],
  ["/app-logs", "/cluster/system-logs"],
  ["/connections", "/business/connections"],
  ["/system/connections", "/business/connections"],
  ["/db-inspect", "/system/db"],
])("redirects legacy %s to %s", async (from, to) => {
  useAuthStore.setState(authenticatedState())
  const router = createMemoryRouter(routes, { initialEntries: [from] })

  render(
    <AppProviders>
      <RouterProvider router={router} />
    </AppProviders>,
  )

  await waitFor(() => {
    expect(router.state.location.pathname + router.state.location.search).toBe(to)
  })
})

test("does not register retired monitor route aliases", () => {
  const appRoute = routes.find((route) => route.path === "/")
  const registeredPaths = appRoute?.children?.map((route) => route.path)

  expect(registeredPaths).not.toContain("monitor")
  expect(registeredPaths).not.toContain("business/monitor")
})

test("does not register the removed topology page or legacy alias", () => {
  const appRoute = routes.find((route) => route.path === "/")
  const registeredPaths = appRoute?.children?.map((route) => route.path)

  expect(registeredPaths).not.toContain("cluster/topology")
  expect(registeredPaths).not.toContain("topology")
})

test("renders the workqueue monitor route", async () => {
  useAuthStore.setState(authenticatedState())
  const router = createMemoryRouter(routes, { initialEntries: ["/cluster/workqueues"] })

  render(
    <AppProviders>
      <RouterProvider router={router} />
    </AppProviders>,
  )

  expect(await screen.findByRole("heading", { name: "Workqueue Monitor" })).toBeInTheDocument()
})

test("renders the cluster live monitor route", async () => {
  useAuthStore.setState(authenticatedState())
  const router = createMemoryRouter(routes, { initialEntries: ["/cluster/monitor"] })

  render(
    <AppProviders>
      <RouterProvider router={router} />
    </AppProviders>,
  )

  expect(await screen.findByRole("heading", { name: "Live Monitor" })).toBeInTheDocument()
  expect(screen.queryByText("UI Preview")).not.toBeInTheDocument()
})

test("renders the cluster system logs route", async () => {
  useAuthStore.setState(authenticatedState())
  const router = createMemoryRouter(routes, { initialEntries: ["/cluster/system-logs"] })

  render(
    <AppProviders>
      <RouterProvider router={router} />
    </AppProviders>,
  )

  expect(await screen.findByRole("heading", { level: 1, name: "Node Process Logs" })).toBeInTheDocument()
  expect(router.state.location.pathname).toBe("/cluster/system-logs")
})

test("normalizes retired controller diagnostics route to tracing", async () => {
  useAuthStore.setState(authenticatedState())
  const router = createMemoryRouter(routes, { initialEntries: ["/controller?node_id=1&tab=controller-logs"] })

  render(
    <AppProviders>
      <RouterProvider router={router} />
    </AppProviders>,
  )

  await screen.findByRole("main")
  expect(router.state.location.pathname + router.state.location.search).toBe(
    "/cluster/diagnostics?node_id=1&tab=trace",
  )
})

test("waits for hydration before showing the login route", () => {
  useAuthStore.setState(createAnonymousAuthState())

  const router = createMemoryRouter(routes, { initialEntries: ["/dashboard"] })

  render(
    <AppProviders>
      <RouterProvider router={router} />
    </AppProviders>,
  )

  expect(screen.queryByRole("heading", { name: /sign in/i })).not.toBeInTheDocument()
  expect(screen.queryByRole("heading", { name: "Cluster Dashboard" })).not.toBeInTheDocument()
})
