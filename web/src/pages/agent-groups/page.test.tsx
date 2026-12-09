import { render, screen, waitFor } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { IntlProvider } from "react-intl"
import { MemoryRouter } from "react-router-dom"
import { afterEach, beforeEach, describe, expect, test, vi } from "vitest"

import { useAuthStore } from "@/auth/auth-store"
import { enMessages } from "@/i18n/messages/en"
import { AgentGroupsPage } from "@/pages/agent-groups/page"

const apiMocks = vi.hoisted(() => ({
  getBusinessChannels: vi.fn(),
  getAgentGroupInspection: vi.fn(),
  getMessages: vi.fn(),
  updateAgentGroupPolicy: vi.fn(),
  updateAgentGroupMemberAttributes: vi.fn(),
  addAgentGroupMembers: vi.fn(),
}))

vi.mock("@/lib/manager-api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/manager-api")>()
  return {
    ...actual,
    getBusinessChannels: apiMocks.getBusinessChannels,
    getAgentGroupInspection: apiMocks.getAgentGroupInspection,
    getMessages: apiMocks.getMessages,
    updateAgentGroupPolicy: apiMocks.updateAgentGroupPolicy,
    updateAgentGroupMemberAttributes: apiMocks.updateAgentGroupMemberAttributes,
    addAgentGroupMembers: apiMocks.addAgentGroupMembers,
  }
})

function renderPage(initialEntry = "/business/agent-groups?channel_id=swarm-room-1") {
  return render(
    <IntlProvider locale="en" messages={enMessages}>
      <MemoryRouter initialEntries={[initialEntry]}>
        <AgentGroupsPage />
      </MemoryRouter>
    </IntlProvider>,
  )
}

describe("AgentGroupsPage", () => {
  beforeEach(() => {
    vi.clearAllMocks()
    useAuthStore.setState({
      permissions: [{ resource: "cluster.channel", actions: ["r", "w"] }],
    })
    apiMocks.getBusinessChannels.mockResolvedValue({
      items: [
        {
          channel_id: "swarm-room-1",
          channel_type: 12,
          slot_id: 7,
          hash_slot: 42,
          ban: false,
          disband: false,
          send_ban: false,
          subscriber_mutation_version: 3,
        },
      ],
      has_more: false,
    })
    apiMocks.getAgentGroupInspection.mockResolvedValue({
      channel_id: "swarm-room-1",
      channel_type: 12,
      target_channel_id: "swarm-room-1",
      target_channel_type: 12,
      policy: {
        max_consecutive_agent_turns: 2,
        max_hop_depth: 4,
        policy_version: 1,
        updated_at: 1700000000,
      },
      guard: {
        consecutive_agent_turns: 2,
        last_human_seq: 1,
        soft_frozen: true,
        remaining_agent_turns: 0,
        tail_scanned_records: 3,
        tail_truncated: false,
      },
      summary: {
        total_members: 2,
        human_count: 1,
        agent_count: 1,
        always_count: 1,
        targeted_count: 1,
        read_only_count: 0,
      },
      members: [
        {
          uid: "alice",
          actor_kind: "human",
          wake_mode: "always",
          read_only: false,
          attr_version: 1,
          updated_at: 1700000000,
        },
        {
          uid: "agent_coder",
          actor_kind: "agent",
          wake_mode: "targeted",
          read_only: false,
          attr_version: 1,
          updated_at: 1700000000,
        },
      ],
    })
    apiMocks.getMessages.mockResolvedValue({
      items: [
        {
          message_id: "9001",
          message_seq: 1,
          client_msg_no: "m1",
          channel_id: "swarm-room-1",
          channel_type: 12,
          from_uid: "alice",
          timestamp: 1700000000,
          payload: btoa(JSON.stringify({ type: 1, content: "Fix rate limit" })),
          agent_routing: {
            trace_id: "tr-ui-1",
            wake_uids: ["agent_coder"],
            hop_depth: 0,
          },
        },
        {
          message_id: "9002",
          message_seq: 2,
          client_msg_no: "m2",
          channel_id: "swarm-room-1",
          channel_type: 12,
          from_uid: "agent_coder",
          timestamp: 1700000005,
          payload: btoa(JSON.stringify({ type: 1, content: "Patch ready" })),
          agent_routing: {
            trace_id: "tr-ui-1",
            causation_msg_id: "9001",
            wake_uids: ["alice"],
            hop_depth: 1,
          },
        },
      ],
      has_more: false,
    })
    apiMocks.updateAgentGroupMemberAttributes.mockResolvedValue({ ok: true })
    apiMocks.updateAgentGroupPolicy.mockResolvedValue({
      max_consecutive_agent_turns: 8,
      max_hop_depth: 4,
      policy_version: 2,
      updated_at: 1700000010,
    })
  })

  afterEach(() => {
    useAuthStore.setState({ permissions: [] })
  })

  test("renders soft-freeze alert, member wake toggle, and trace relay chain", async () => {
    const user = userEvent.setup()
    renderPage()

    expect(await screen.findByText(/Soft-frozen \(31\)/i)).toBeInTheDocument()
    expect(screen.getByRole("alert")).toHaveTextContent(/reason_code=31/i)
    expect(screen.getByText("agent_coder")).toBeInTheDocument()

    // Toggle agent_coder wake_mode from targeted -> always.
    await user.click(screen.getByRole("button", { name: /Switch to always/i }))
    await waitFor(() => {
      expect(apiMocks.updateAgentGroupMemberAttributes).toHaveBeenCalledWith("swarm-room-1", [
        { uid: "agent_coder", wake_mode: "always" },
      ])
    })

    // Switch to Trace relay chain tab and verify causal chain hops render.
    await user.click(screen.getByRole("tab", { name: /Trace relay chain/i }))
    expect(await screen.findByText("tr-ui-1")).toBeInTheDocument()
    expect(screen.getByText("Fix rate limit")).toBeInTheDocument()
    expect(screen.getByText("Patch ready")).toBeInTheDocument()
    expect(screen.getByText(/caused by #9001/i)).toBeInTheDocument()
  })

  test("hides mutation controls when user only has cluster.channel:r permission", async () => {
    useAuthStore.setState({
      permissions: [{ resource: "cluster.channel", actions: ["r"] }],
    })
    renderPage()

    expect(await screen.findByText("agent_coder")).toBeInTheDocument()
    expect(screen.queryByRole("button", { name: /Edit policy/i })).not.toBeInTheDocument()
    expect(screen.queryByRole("button", { name: /Add member/i })).not.toBeInTheDocument()
    expect(screen.queryByRole("button", { name: /Switch to always/i })).not.toBeInTheDocument()
  })
})
