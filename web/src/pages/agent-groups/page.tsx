import { useCallback, useEffect, useMemo, useRef, useState, type FormEvent } from "react"
import { useIntl } from "react-intl"
import { Link, useSearchParams } from "react-router-dom"
import { AlertTriangle, Bot, ExternalLink, Plus, RefreshCw, SlidersHorizontal, User } from "lucide-react"

import { useAuthStore } from "@/auth/auth-store"
import { hasManagerPermission } from "@/auth/permissions"
import { ActionFormDialog } from "@/components/manager/action-form-dialog"
import { ResourceState } from "@/components/manager/resource-state"
import { PageContainer } from "@/components/shell/page-container"
import { PageHeader } from "@/components/shell/page-header"
import { PageTabs } from "@/components/shell/page-tabs"
import { SectionCard } from "@/components/shell/section-card"
import { StatusMetricCard } from "@/components/shell/status-metric-card"
import { Button } from "@/components/ui/button"
import {
  ManagerApiError,
  addAgentGroupMembers,
  getAgentGroupInspection,
  getBusinessChannels,
  getMessages,
  updateAgentGroupMemberAttributes,
  updateAgentGroupPolicy,
} from "@/lib/manager-api"
import type {
  AgentGroupMemberSpecInput,
  ManagerBusinessChannelListItem,
  ManagerAgentGroupInspectionResponse,
  ManagerAgentGroupMember,
  ManagerMessage,
} from "@/lib/manager-api.types"
import { decodeManagerMessagePayload } from "@/lib/manager-message-payload"

type ActiveTab = "members" | "traces"

type TraceGroup = {
  traceId: string
  messages: ManagerMessage[]
}

function mapErrorKind(error: Error | null) {
  if (!(error instanceof ManagerApiError)) {
    return "error" as const
  }
  if (error.status === 403) {
    return "forbidden" as const
  }
  if (error.status === 503) {
    return "unavailable" as const
  }
  return "error" as const
}

function formatUnixSeconds(ts: number) {
  if (!ts) {
    return "-"
  }
  return new Date(ts * 1000).toLocaleString()
}

function decodePreviewText(payloadB64: string) {
  const decoded = decodeManagerMessagePayload(payloadB64)
  if (!decoded) {
    return ""
  }
  try {
    const parsed = JSON.parse(decoded) as Record<string, unknown>
    if (typeof parsed.content === "string") {
      return parsed.content
    }
  } catch {
    // Plain non-JSON payload text.
  }
  return decoded
}

function groupMessagesByTrace(messages: ManagerMessage[], traceFilter: string): TraceGroup[] {
  const needle = traceFilter.trim().toLowerCase()
  const ordered = [...messages].sort((a, b) => a.message_seq - b.message_seq)
  const buckets = new Map<string, ManagerMessage[]>()
  for (const msg of ordered) {
    const traceId = msg.agent_routing?.trace_id?.trim() ?? ""
    if (needle && !traceId.toLowerCase().includes(needle)) {
      continue
    }
    const key = traceId || "__untraced__"
    const existing = buckets.get(key)
    if (existing) {
      existing.push(msg)
    } else {
      buckets.set(key, [msg])
    }
  }
  return Array.from(buckets.entries())
    .map(([key, items]) => ({
      traceId: key === "__untraced__" ? "" : key,
      messages: items,
    }))
    .sort((a, b) => {
      const seqA = a.messages[a.messages.length - 1]?.message_seq ?? 0
      const seqB = b.messages[b.messages.length - 1]?.message_seq ?? 0
      return seqB - seqA
    })
}

export function AgentGroupsPage() {
  const intl = useIntl()
  const permissions = useAuthStore((state) => state.permissions)
  const canWrite = hasManagerPermission(permissions, "cluster.channel", "w")
  const [searchParams, setSearchParams] = useSearchParams()

  const selectedChannelId = searchParams.get("channel_id")?.trim() ?? ""
  const activeThreadRoot = searchParams.get("thread_root_message_id")?.trim() ?? ""

  const [roomSearch, setRoomSearch] = useState("")
  const [rooms, setRooms] = useState<ManagerBusinessChannelListItem[]>([])
  const [roomsLoading, setRoomsLoading] = useState(true)
  const [roomsError, setRoomsError] = useState<Error | null>(null)

  const [inspection, setInspection] = useState<ManagerAgentGroupInspectionResponse | null>(null)
  const [inspectLoading, setInspectLoading] = useState(false)
  const [inspectError, setInspectError] = useState<Error | null>(null)

  const [messages, setMessages] = useState<ManagerMessage[]>([])
  const [messagesLoading, setMessagesLoading] = useState(false)

  const [activeTab, setActiveTab] = useState<ActiveTab>("members")
  const [memberFilter, setMemberFilter] = useState("")
  const [traceFilter, setTraceFilter] = useState("")
  const [threadRootInput, setThreadRootInput] = useState(activeThreadRoot)
  const [mutatingUid, setMutatingUid] = useState<string | null>(null)
  const [mutationError, setMutationError] = useState<string | null>(null)

  const [policyDialogOpen, setPolicyDialogOpen] = useState(false)
  const [policyTurnsInput, setPolicyTurnsInput] = useState("16")
  const [policyHopInput, setPolicyHopInput] = useState("16")
  const [policyPending, setPolicyPending] = useState(false)
  const [policyDialogError, setPolicyDialogError] = useState<string | undefined>(undefined)

  const [addDialogOpen, setAddDialogOpen] = useState(false)
  const [newMemberUid, setNewMemberUid] = useState("")
  const [newMemberRole, setNewMemberRole] = useState<NonNullable<AgentGroupMemberSpecInput["role"]>>("agent")
  const [addPending, setAddPending] = useState(false)
  const [addDialogError, setAddDialogError] = useState<string | undefined>(undefined)

  const inspectReqRef = useRef(0)

  const selectRoom = useCallback(
    (channelId: string, threadRoot = "") => {
      setThreadRootInput(threadRoot)
      const next = new URLSearchParams(searchParams)
      if (channelId) {
        next.set("channel_id", channelId)
      } else {
        next.delete("channel_id")
      }
      if (threadRoot) {
        next.set("thread_root_message_id", threadRoot)
      } else {
        next.delete("thread_root_message_id")
      }
      setSearchParams(next, { replace: true })
    },
    [searchParams, setSearchParams],
  )

  const fetchRooms = useCallback(
    async (keyword: string) => {
      const page = await getBusinessChannels({
        type: 12,
        limit: 100,
        keyword: keyword.trim() || undefined,
      })
      return page.items
    },
    [],
  )

  const refreshRoomsNow = useCallback(async () => {
    setRoomsLoading(true)
    setRoomsError(null)
    try {
      const items = await fetchRooms(roomSearch)
      setRooms(items)
      if (!selectedChannelId && items.length > 0) {
        selectRoom(items[0].channel_id)
      }
    } catch (err) {
      setRoomsError(err instanceof Error ? err : new Error("Failed to load AgentGroup rooms"))
    } finally {
      setRoomsLoading(false)
    }
  }, [fetchRooms, roomSearch, selectedChannelId, selectRoom])

  const loadInspection = useCallback(async (channelId: string, threadRoot: string) => {
    if (!channelId) {
      setInspection(null)
      setMessages([])
      setInspectError(null)
      return
    }
    const reqId = inspectReqRef.current + 1
    inspectReqRef.current = reqId
    setInspectLoading(true)
    setInspectError(null)
    setMutationError(null)
    try {
      const detail = await getAgentGroupInspection(channelId, threadRoot || undefined)
      if (inspectReqRef.current !== reqId) {
        return
      }
      setInspection(detail)
      setMessagesLoading(true)
      try {
        const msgPage = await getMessages({
          channelId: detail.target_channel_id,
          channelType: detail.target_channel_type,
          limit: 100,
        })
        if (inspectReqRef.current === reqId) {
          setMessages(msgPage.items)
        }
      } catch {
        if (inspectReqRef.current === reqId) {
          setMessages([])
        }
      } finally {
        if (inspectReqRef.current === reqId) {
          setMessagesLoading(false)
        }
      }
    } catch (err) {
      if (inspectReqRef.current !== reqId) {
        return
      }
      setInspection(null)
      setMessages([])
      setInspectError(err instanceof Error ? err : new Error("Failed to inspect AgentGroup"))
    } finally {
      if (inspectReqRef.current === reqId) {
        setInspectLoading(false)
      }
    }
  }, [])

  useEffect(() => {
    let cancelled = false
    void fetchRooms(roomSearch)
      .then((items) => {
        if (cancelled) {
          return
        }
        setRooms(items)
        setRoomsError(null)
        setRoomsLoading(false)
        if (!selectedChannelId && items.length > 0) {
          selectRoom(items[0].channel_id)
        }
      })
      .catch((err: unknown) => {
        if (cancelled) {
          return
        }
        setRoomsError(err instanceof Error ? err : new Error("Failed to load AgentGroup rooms"))
        setRoomsLoading(false)
      })
    return () => {
      cancelled = true
    }
  }, [fetchRooms, roomSearch, selectedChannelId, selectRoom])

  useEffect(() => {
    let cancelled = false
    if (!selectedChannelId) {
      return undefined
    }
    const reqId = inspectReqRef.current + 1
    inspectReqRef.current = reqId
    void getAgentGroupInspection(selectedChannelId, activeThreadRoot || undefined)
      .then(async (detail) => {
        if (cancelled || inspectReqRef.current !== reqId) {
          return
        }
        setInspection(detail)
        setInspectError(null)
        setInspectLoading(false)
        setMessagesLoading(true)
        try {
          const msgPage = await getMessages({
            channelId: detail.target_channel_id,
            channelType: detail.target_channel_type,
            limit: 100,
          })
          if (!cancelled && inspectReqRef.current === reqId) {
            setMessages(msgPage.items)
          }
        } catch {
          if (!cancelled && inspectReqRef.current === reqId) {
            setMessages([])
          }
        } finally {
          if (!cancelled && inspectReqRef.current === reqId) {
            setMessagesLoading(false)
          }
        }
      })
      .catch((err: unknown) => {
        if (cancelled || inspectReqRef.current !== reqId) {
          return
        }
        setInspection(null)
        setMessages([])
        setInspectError(err instanceof Error ? err : new Error("Failed to inspect AgentGroup"))
        setInspectLoading(false)
      })
    return () => {
      cancelled = true
    }
  }, [selectedChannelId, activeThreadRoot])

  const filteredMembers = useMemo(() => {
    if (!inspection) {
      return []
    }
    const needle = memberFilter.trim().toLowerCase()
    if (!needle) {
      return inspection.members
    }
    return inspection.members.filter((m) => m.uid.toLowerCase().includes(needle))
  }, [inspection, memberFilter])

  const memberActorMap = useMemo(() => {
    const map = new Map<string, "human" | "agent">()
    if (inspection) {
      for (const m of inspection.members) {
        map.set(m.uid, m.actor_kind)
      }
    }
    return map
  }, [inspection])

  const traceGroups = useMemo(() => groupMessagesByTrace(messages, traceFilter), [messages, traceFilter])

  async function handleToggleWakeMode(member: ManagerAgentGroupMember) {
    if (!inspection || !canWrite) {
      return
    }
    const nextMode = member.wake_mode === "always" ? "targeted" : "always"
    setMutatingUid(member.uid)
    setMutationError(null)
    try {
      await updateAgentGroupMemberAttributes(inspection.channel_id, [
        { uid: member.uid, wake_mode: nextMode },
      ])
      await loadInspection(inspection.channel_id, activeThreadRoot)
    } catch (err) {
      setMutationError(err instanceof Error ? err.message : "Failed to update wake_mode")
    } finally {
      setMutatingUid(null)
    }
  }

  async function handleToggleReadOnly(member: ManagerAgentGroupMember) {
    if (!inspection || !canWrite) {
      return
    }
    setMutatingUid(member.uid)
    setMutationError(null)
    try {
      await updateAgentGroupMemberAttributes(inspection.channel_id, [
        { uid: member.uid, read_only: !member.read_only },
      ])
      await loadInspection(inspection.channel_id, activeThreadRoot)
    } catch (err) {
      setMutationError(err instanceof Error ? err.message : "Failed to update read_only")
    } finally {
      setMutatingUid(null)
    }
  }

  function openPolicyDialog() {
    if (!inspection) {
      return
    }
    setPolicyTurnsInput(String(inspection.policy.max_consecutive_agent_turns))
    setPolicyHopInput(String(inspection.policy.max_hop_depth))
    setPolicyDialogError(undefined)
    setPolicyDialogOpen(true)
  }

  async function submitPolicyUpdate(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!inspection) {
      return
    }
    const turns = Number(policyTurnsInput)
    const hop = Number(policyHopInput)
    if (!Number.isInteger(turns) || turns < 1 || turns > 64 || !Number.isInteger(hop) || hop < 1 || hop > 64) {
      setPolicyDialogError("Values must be integers between 1 and 64.")
      return
    }
    setPolicyPending(true)
    setPolicyDialogError(undefined)
    try {
      await updateAgentGroupPolicy(inspection.channel_id, {
        maxConsecutiveAgentTurns: turns,
        maxHopDepth: hop,
      })
      setPolicyDialogOpen(false)
      await loadInspection(inspection.channel_id, activeThreadRoot)
    } catch (err) {
      setPolicyDialogError(err instanceof Error ? err.message : "Failed to update policy")
    } finally {
      setPolicyPending(false)
    }
  }

  async function submitAddMember(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!inspection) {
      return
    }
    const uid = newMemberUid.trim()
    if (!uid) {
      setAddDialogError("UID is required.")
      return
    }
    setAddPending(true)
    setAddDialogError(undefined)
    try {
      await addAgentGroupMembers(inspection.channel_id, [{ uid, role: newMemberRole }])
      setNewMemberUid("")
      setAddDialogOpen(false)
      await loadInspection(inspection.channel_id, activeThreadRoot)
    } catch (err) {
      setAddDialogError(err instanceof Error ? err.message : "Failed to add member")
    } finally {
      setAddPending(false)
    }
  }

  function applyThreadScope(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!selectedChannelId) {
      return
    }
    selectRoom(selectedChannelId, threadRootInput.trim())
  }

  return (
    <PageContainer className="space-y-6">
      <PageHeader
        actions={
          <div className="flex flex-wrap items-center gap-2">
            <Button
              onClick={() => {
                void refreshRoomsNow()
                if (selectedChannelId) {
                  void loadInspection(selectedChannelId, activeThreadRoot)
                }
              }}
              size="sm"
              variant="outline"
            >
              <RefreshCw className="mr-1.5 h-3.5 w-3.5" />
              {intl.formatMessage({ id: "agentGroups.refresh" })}
            </Button>
            {inspection && canWrite ? (
              <>
                <Button onClick={openPolicyDialog} size="sm" variant="outline">
                  <SlidersHorizontal className="mr-1.5 h-3.5 w-3.5" />
                  {intl.formatMessage({ id: "agentGroups.editPolicy" })}
                </Button>
                <Button
                  onClick={() => {
                    setAddDialogError(undefined)
                    setAddDialogOpen(true)
                  }}
                  size="sm"
                >
                  <Plus className="mr-1.5 h-3.5 w-3.5" />
                  {intl.formatMessage({ id: "agentGroups.addMember" })}
                </Button>
              </>
            ) : null}
          </div>
        }
        description={intl.formatMessage({ id: "nav.agentGroups.description" })}
        title={intl.formatMessage({ id: "nav.agentGroups.title" })}
      />

      <div className="grid grid-cols-1 gap-6 lg:grid-cols-12">
        <div className="lg:col-span-4">
          <SectionCard
            description={intl.formatMessage({ id: "agentGroups.directoryDescription" })}
            title={intl.formatMessage({ id: "agentGroups.directoryTitle" })}
          >
            <div className="space-y-3">
              <input
                className="min-h-9 w-full rounded-md border border-input bg-background px-3 py-1.5 text-sm"
                onChange={(e) => setRoomSearch(e.target.value)}
                placeholder={intl.formatMessage({ id: "agentGroups.searchPlaceholder" })}
                value={roomSearch}
              />

              {roomsLoading ? (
                <ResourceState kind="loading" title={intl.formatMessage({ id: "common.loading" })} />
              ) : roomsError ? (
                <ResourceState
                  description={roomsError.message}
                  kind={mapErrorKind(roomsError)}
                  title={intl.formatMessage({ id: "agentGroups.directoryTitle" })}
                />
              ) : rooms.length === 0 ? (
                <ResourceState
                  kind="empty"
                  title={intl.formatMessage({ id: "agentGroups.emptyRooms" })}
                />
              ) : (
                <div className="divide-y divide-border rounded-md border border-border">
                  {rooms.map((room) => {
                    const active = room.channel_id === selectedChannelId
                    return (
                      <button
                        className={`flex w-full items-center justify-between gap-2 px-3 py-2.5 text-left transition-colors ${
                          active ? "bg-muted font-medium text-foreground" : "hover:bg-muted/50 text-foreground"
                        }`}
                        key={room.channel_id}
                        onClick={() => selectRoom(room.channel_id)}
                        type="button"
                      >
                        <div className="min-w-0">
                          <div className="truncate font-mono text-sm">{room.channel_id}</div>
                          <div className="mt-0.5 text-xs text-muted-foreground">
                            slot #{room.slot_id} ·{" "}
                            {room.disband
                              ? "disbanded"
                              : room.ban
                                ? "banned"
                                : room.send_ban
                                  ? "send_ban"
                                  : "active"}
                          </div>
                        </div>
                        <Bot className="h-4 w-4 shrink-0 text-muted-foreground" />
                      </button>
                    )
                  })}
                </div>
              )}
            </div>
          </SectionCard>
        </div>

        <div className="space-y-6 lg:col-span-8">
          {!selectedChannelId ? (
            <ResourceState
              kind="empty"
              title={intl.formatMessage({ id: "agentGroups.selectPrompt" })}
            />
          ) : inspectLoading && !inspection ? (
            <ResourceState kind="loading" title={intl.formatMessage({ id: "common.loading" })} />
          ) : inspectError ? (
            <ResourceState
              description={inspectError.message}
              kind={mapErrorKind(inspectError)}
              title={selectedChannelId}
            />
          ) : inspection ? (
            <>
              <div className="flex flex-wrap items-center justify-between gap-3 rounded-md border border-border bg-card px-4 py-3">
                <div className="min-w-0">
                  <div className="font-mono text-base font-medium text-foreground">
                    {inspection.target_channel_id}
                  </div>
                  <div className="text-xs text-muted-foreground">
                    channel_type={inspection.target_channel_type}
                    {inspection.target_channel_id !== inspection.channel_id
                      ? ` · parent=${inspection.channel_id}`
                      : ""}
                  </div>
                </div>
                <Button asChild size="sm" variant="outline">
                  <Link
                    to={`/business/messages?channel_id=${encodeURIComponent(inspection.target_channel_id)}&channel_type=${inspection.target_channel_type}`}
                  >
                    <ExternalLink className="mr-1.5 h-3.5 w-3.5" />
                    {intl.formatMessage({ id: "agentGroups.openMessages" })}
                  </Link>
                </Button>
              </div>

              {inspection.guard.soft_frozen ? (
                <div
                  className="flex items-start gap-3 rounded-md border border-destructive/40 bg-destructive/10 px-4 py-3 text-sm text-destructive"
                  role="alert"
                >
                  <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0" />
                  <p>{intl.formatMessage({ id: "agentGroups.frozenBanner" })}</p>
                </div>
              ) : null}

              <div className="grid grid-cols-1 gap-4 md:grid-cols-3">
                <StatusMetricCard
                  description={intl.formatMessage(
                    { id: "agentGroups.metric.guardTurnsDetail" },
                    {
                      turns: inspection.guard.consecutive_agent_turns,
                      max: inspection.policy.max_consecutive_agent_turns,
                      seq: inspection.guard.last_human_seq,
                    },
                  )}
                  label={intl.formatMessage({ id: "agentGroups.metric.guardStatus" })}
                  tone={inspection.guard.soft_frozen ? "error" : "healthy"}
                  value={intl.formatMessage({
                    id: inspection.guard.soft_frozen
                      ? "agentGroups.metric.guardFrozen"
                      : "agentGroups.metric.guardActive",
                  })}
                />
                <StatusMetricCard
                  description={intl.formatMessage(
                    { id: "agentGroups.metric.policyVersion" },
                    {
                      version: inspection.policy.policy_version,
                      remaining: inspection.guard.remaining_agent_turns,
                    },
                  )}
                  label={intl.formatMessage({ id: "agentGroups.metric.hopLimit" })}
                  tone="healthy"
                  value={inspection.policy.max_hop_depth}
                />
                <StatusMetricCard
                  description={intl.formatMessage(
                    { id: "agentGroups.metric.membersDetail" },
                    {
                      humans: inspection.summary.human_count,
                      agents: inspection.summary.agent_count,
                      always: inspection.summary.always_count,
                      targeted: inspection.summary.targeted_count,
                      readOnly: inspection.summary.read_only_count,
                    },
                  )}
                  label={intl.formatMessage({ id: "agentGroups.metric.members" })}
                  tone="muted"
                  value={inspection.summary.total_members}
                />
              </div>

              <form
                className="flex flex-wrap items-end gap-2 rounded-md border border-border bg-card px-4 py-3"
                onSubmit={applyThreadScope}
              >
                <div className="min-w-60 flex-1 space-y-1">
                  <label className="text-xs font-medium text-muted-foreground" htmlFor="agent-group-thread-root">
                    {intl.formatMessage({ id: "agentGroups.threadScopeLabel" })}
                  </label>
                  <input
                    className="min-h-9 w-full rounded-md border border-input bg-background px-3 py-1.5 text-sm"
                    id="agent-group-thread-root"
                    onChange={(e) => setThreadRootInput(e.target.value)}
                    placeholder={intl.formatMessage({ id: "agentGroups.threadScopePlaceholder" })}
                    value={threadRootInput}
                  />
                </div>
                <Button size="sm" type="submit" variant="outline">
                  {intl.formatMessage({ id: "agentGroups.threadScopeApply" })}
                </Button>
                {activeThreadRoot ? (
                  <Button
                    onClick={() => selectRoom(selectedChannelId, "")}
                    size="sm"
                    type="button"
                    variant="ghost"
                  >
                    {intl.formatMessage({ id: "agentGroups.threadScopeClear" })}
                  </Button>
                ) : null}
              </form>

              <div className="rounded-md border border-border bg-card">
                <PageTabs
                  activeTab={activeTab}
                  onTabChange={(next) => setActiveTab(next as ActiveTab)}
                  tabs={[
                    {
                      id: "members",
                      label: intl.formatMessage({ id: "agentGroups.tab.members" }),
                    },
                    {
                      id: "traces",
                      label: intl.formatMessage({ id: "agentGroups.tab.traces" }),
                    },
                  ]}
                />

                <div className="p-5">
                  {activeTab === "members" ? (
                    <div className="space-y-4">
                      <input
                        className="min-h-9 w-full rounded-md border border-input bg-background px-3 py-1.5 text-sm"
                        onChange={(e) => setMemberFilter(e.target.value)}
                        placeholder={intl.formatMessage({ id: "agentGroups.memberFilterPlaceholder" })}
                        value={memberFilter}
                      />
                      {mutationError ? (
                        <p className="text-sm text-destructive" role="alert">
                          {mutationError}
                        </p>
                      ) : null}
                      {filteredMembers.length === 0 ? (
                        <ResourceState
                          kind="empty"
                          title={intl.formatMessage({ id: "agentGroups.member.empty" })}
                        />
                      ) : (
                        <div className="overflow-x-auto">
                          <table className="w-full border-collapse text-sm">
                            <thead>
                              <tr className="border-b border-border text-left text-xs uppercase text-muted-foreground">
                                <th className="py-2 pr-3 font-medium">
                                  {intl.formatMessage({ id: "agentGroups.member.uid" })}
                                </th>
                                <th className="py-2 pr-3 font-medium">
                                  {intl.formatMessage({ id: "agentGroups.member.actorKind" })}
                                </th>
                                <th className="py-2 pr-3 font-medium">
                                  {intl.formatMessage({ id: "agentGroups.member.wakeMode" })}
                                </th>
                                <th className="py-2 pr-3 font-medium">
                                  {intl.formatMessage({ id: "agentGroups.member.readOnly" })}
                                </th>
                                <th className="py-2 pr-3 font-medium">
                                  {intl.formatMessage({ id: "agentGroups.member.version" })}
                                </th>
                                {canWrite ? (
                                  <th className="py-2 text-right font-medium">
                                    {intl.formatMessage({ id: "agentGroups.member.actions" })}
                                  </th>
                                ) : null}
                              </tr>
                            </thead>
                            <tbody className="divide-y divide-border">
                              {filteredMembers.map((member) => {
                                const busy = mutatingUid === member.uid
                                const nextWake = member.wake_mode === "always" ? "targeted" : "always"
                                return (
                                  <tr key={member.uid}>
                                    <td className="py-2.5 pr-3 font-mono text-xs text-foreground">{member.uid}</td>
                                    <td className="py-2.5 pr-3">
                                      <span className="inline-flex items-center gap-1 rounded border border-border px-2 py-0.5 font-mono text-xs">
                                        {member.actor_kind === "agent" ? (
                                          <Bot className="h-3 w-3" />
                                        ) : (
                                          <User className="h-3 w-3" />
                                        )}
                                        {member.actor_kind}
                                      </span>
                                    </td>
                                    <td className="py-2.5 pr-3 font-mono text-xs">{member.wake_mode}</td>
                                    <td className="py-2.5 pr-3 font-mono text-xs">
                                      {member.read_only ? "true" : "false"}
                                    </td>
                                    <td className="py-2.5 pr-3 font-mono text-xs text-muted-foreground">
                                      v{member.attr_version}
                                    </td>
                                    {canWrite ? (
                                      <td className="py-2.5 text-right">
                                        <div className="inline-flex flex-wrap justify-end gap-1.5">
                                          <Button
                                            disabled={busy}
                                            onClick={() => {
                                              void handleToggleWakeMode(member)
                                            }}
                                            size="sm"
                                            variant="outline"
                                          >
                                            {intl.formatMessage(
                                              { id: "agentGroups.member.toggleWake" },
                                              { mode: nextWake },
                                            )}
                                          </Button>
                                          <Button
                                            disabled={busy}
                                            onClick={() => {
                                              void handleToggleReadOnly(member)
                                            }}
                                            size="sm"
                                            variant="outline"
                                          >
                                            {intl.formatMessage(
                                              { id: "agentGroups.member.toggleReadOnly" },
                                              { value: member.read_only ? "false" : "true" },
                                            )}
                                          </Button>
                                        </div>
                                      </td>
                                    ) : null}
                                  </tr>
                                )
                              })}
                            </tbody>
                          </table>
                        </div>
                      )}
                    </div>
                  ) : (
                    <div className="space-y-4">
                      <input
                        className="min-h-9 w-full rounded-md border border-input bg-background px-3 py-1.5 text-sm"
                        onChange={(e) => setTraceFilter(e.target.value)}
                        placeholder={intl.formatMessage({ id: "agentGroups.trace.filterPlaceholder" })}
                        value={traceFilter}
                      />
                      {messagesLoading ? (
                        <ResourceState kind="loading" title={intl.formatMessage({ id: "common.loading" })} />
                      ) : traceGroups.length === 0 ? (
                        <ResourceState
                          kind="empty"
                          title={intl.formatMessage({ id: "agentGroups.trace.empty" })}
                        />
                      ) : (
                        <div className="space-y-4">
                          {traceGroups.map((group) => (
                            <section
                              className="rounded-md border border-border bg-background"
                              key={group.traceId || "__untraced__"}
                            >
                              <div className="flex flex-wrap items-center justify-between gap-2 border-b border-border px-4 py-2.5">
                                <span className="font-mono text-xs font-medium text-foreground">
                                  {group.traceId || intl.formatMessage({ id: "agentGroups.trace.untracedGroup" })}
                                </span>
                                <span className="font-mono text-xs text-muted-foreground">
                                  {intl.formatMessage(
                                    { id: "agentGroups.trace.hops" },
                                    { count: group.messages.length },
                                  )}
                                </span>
                              </div>
                              <ol className="divide-y divide-border">
                                {group.messages.map((msg) => {
                                  const ar = msg.agent_routing
                                  const actorKind = memberActorMap.get(msg.from_uid)
                                  const hop = ar?.hop_depth ?? 0
                                  const atLimit = hop >= inspection.policy.max_hop_depth
                                  return (
                                    <li className="space-y-1.5 px-4 py-3" key={msg.message_id}>
                                      <div className="flex flex-wrap items-center justify-between gap-2">
                                        <div className="flex flex-wrap items-center gap-2">
                                          <span
                                            className={`rounded border px-1.5 py-0.5 font-mono text-[11px] ${
                                              atLimit
                                                ? "border-destructive/50 bg-destructive/10 text-destructive"
                                                : "border-border bg-muted text-foreground"
                                            }`}
                                          >
                                            {intl.formatMessage({ id: "agentGroups.trace.hopBadge" }, { hop })}
                                          </span>
                                          <span className="font-mono text-xs font-medium text-foreground">
                                            {msg.from_uid}
                                          </span>
                                          {actorKind ? (
                                            <span className="rounded border border-border px-1.5 py-0.5 font-mono text-[11px] text-muted-foreground">
                                              {actorKind}
                                            </span>
                                          ) : null}
                                          <span className="font-mono text-[11px] text-muted-foreground">
                                            seq #{msg.message_seq} · id {msg.message_id}
                                          </span>
                                        </div>
                                        <span className="font-mono text-[11px] text-muted-foreground">
                                          {formatUnixSeconds(msg.timestamp)}
                                        </span>
                                      </div>

                                      <p className="text-sm text-foreground">
                                        {decodePreviewText(msg.payload) || "-"}
                                      </p>

                                      <div className="flex flex-wrap items-center gap-2 text-xs text-muted-foreground">
                                        {ar?.causation_msg_id ? (
                                          <span className="font-mono">
                                            {intl.formatMessage(
                                              { id: "agentGroups.trace.causation" },
                                              { id: ar.causation_msg_id },
                                            )}
                                          </span>
                                        ) : null}
                                        {ar?.wake_all ? (
                                          <span className="rounded border border-border px-1.5 py-0.5 font-mono text-[11px]">
                                            {intl.formatMessage({ id: "agentGroups.trace.wakeAll" })}
                                          </span>
                                        ) : ar?.wake_uids && ar.wake_uids.length > 0 ? (
                                          <span className="rounded border border-border px-1.5 py-0.5 font-mono text-[11px]">
                                            {intl.formatMessage(
                                              { id: "agentGroups.trace.wakeUids" },
                                              { uids: ar.wake_uids.join(", ") },
                                            )}
                                          </span>
                                        ) : null}
                                      </div>
                                    </li>
                                  )
                                })}
                              </ol>
                            </section>
                          ))}
                        </div>
                      )}
                    </div>
                  )}
                </div>
              </div>
            </>
          ) : null}
        </div>
      </div>

      <ActionFormDialog
        description={intl.formatMessage({ id: "agentGroups.policyDialog.description" })}
        error={policyDialogError}
        onOpenChange={setPolicyDialogOpen}
        onSubmit={(e) => {
          void submitPolicyUpdate(e)
        }}
        open={policyDialogOpen}
        pending={policyPending}
        submitLabel={intl.formatMessage({ id: "agentGroups.policyDialog.submit" })}
        title={intl.formatMessage({ id: "agentGroups.policyDialog.title" })}
      >
        <div className="space-y-1">
          <label className="text-xs font-medium text-muted-foreground" htmlFor="ag-policy-turns">
            {intl.formatMessage({ id: "agentGroups.policyDialog.maxTurns" })}
          </label>
          <input
            className="min-h-9 w-full rounded-md border border-input bg-background px-3 py-1.5 text-sm"
            id="ag-policy-turns"
            max={64}
            min={1}
            onChange={(e) => setPolicyTurnsInput(e.target.value)}
            type="number"
            value={policyTurnsInput}
          />
        </div>
        <div className="space-y-1">
          <label className="text-xs font-medium text-muted-foreground" htmlFor="ag-policy-hop">
            {intl.formatMessage({ id: "agentGroups.policyDialog.maxHop" })}
          </label>
          <input
            className="min-h-9 w-full rounded-md border border-input bg-background px-3 py-1.5 text-sm"
            id="ag-policy-hop"
            max={64}
            min={1}
            onChange={(e) => setPolicyHopInput(e.target.value)}
            type="number"
            value={policyHopInput}
          />
        </div>
      </ActionFormDialog>

      <ActionFormDialog
        description={intl.formatMessage({ id: "agentGroups.addMemberDialog.description" })}
        error={addDialogError}
        onOpenChange={setAddDialogOpen}
        onSubmit={(e) => {
          void submitAddMember(e)
        }}
        open={addDialogOpen}
        pending={addPending}
        submitLabel={intl.formatMessage({ id: "agentGroups.addMemberDialog.submit" })}
        title={intl.formatMessage({ id: "agentGroups.addMemberDialog.title" })}
      >
        <div className="space-y-1">
          <label className="text-xs font-medium text-muted-foreground" htmlFor="ag-member-uid">
            {intl.formatMessage({ id: "agentGroups.addMemberDialog.uid" })}
          </label>
          <input
            className="min-h-9 w-full rounded-md border border-input bg-background px-3 py-1.5 text-sm"
            id="ag-member-uid"
            onChange={(e) => setNewMemberUid(e.target.value)}
            placeholder="agent_reviewer"
            value={newMemberUid}
          />
        </div>
        <div className="space-y-1">
          <label className="text-xs font-medium text-muted-foreground" htmlFor="ag-member-role">
            {intl.formatMessage({ id: "agentGroups.addMemberDialog.role" })}
          </label>
          <select
            className="flex h-9 w-full rounded-md border border-input bg-transparent px-3 py-1 text-sm shadow-xs focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-ring"
            id="ag-member-role"
            onChange={(e) =>
              setNewMemberRole(e.target.value as NonNullable<AgentGroupMemberSpecInput["role"]>)
            }
            value={newMemberRole}
          >
            <option value="agent">agent (agent · targeted)</option>
            <option value="coordinator">coordinator (agent · always)</option>
            <option value="human">human (human · always)</option>
            <option value="observer">observer (human · read_only)</option>
          </select>
        </div>
      </ActionFormDialog>
    </PageContainer>
  )
}
