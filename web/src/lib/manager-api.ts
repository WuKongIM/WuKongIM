import { getManagerApiBaseUrl } from "@/lib/env"
import type {
  AgentGroupMemberAttrPatchInput,
  AgentGroupMemberSpecInput,
  ChannelRuntimeMetaListParams,
  ChannelClusterUnhealthyParams,
  ControllerTaskAuditListParams,
  ControllerTaskListParams,
  ControllerLogListParams,
  ConnectionDetailParams,
  ConnectionListParams,
  CreateDiagnosticsTrackingRuleInput,
  DiagnosticsCommonParams,
  DiagnosticsEventsParams,
  DiagnosticsMessageParams,
  DistributedTaskListParams,
  KickUserInput,
  KickUserResponse,
  ManagerChannelRuntimeMetaDetailResponse,
  ManagerChannelRuntimeMetaListResponse,
  ManagerChannelClusterSummaryResponse,
  ManagerChannelClusterUnhealthyResponse,
  ManagerChannelClusterReplicaDetailResponse,
  ManagerChannelClusterRepairResponse,
  ManagerChannelClusterLeaderTransferResponse,
  ManagerConnectionDetailResponse,
  ManagerControllerLogsResponse,
  ManagerControllerRaftCompactResponse,
  ManagerControllerRaftStatusResponse,
  ManagerControllerTask,
  ManagerControllerTaskAuditEventsResponse,
  ManagerControllerTaskAuditsResponse,
  ManagerControllerTasksResponse,
  ManagerConnectionsResponse,
  ManagerDBInspectDescribeResponse,
  ManagerDBInspectQueryInput,
  ManagerDBInspectQueryResponse,
  ManagerDBInspectTablesResponse,
  ManagerDiagnosticsTrackingDeleteResponse,
  ManagerDiagnosticsTrackingListResponse,
  ManagerDiagnosticsTrackingMutationResponse,
  ManagerDiagnosticsResponse,
  ManagerDistributedTaskDetailResponse,
  ManagerDistributedTaskDomain,
  ManagerDistributedTasksResponse,
  ManagerDistributedTasksSummaryResponse,
  ManagerDynamicNodeDiagnosticsLimits,
  ManagerDynamicNodeDiagnosticsResponse,
  ManagerJoinNodeInput,
  ManagerJoinNodeResponse,
  ManagerActivateNodeResponse,
  ManagerAgentGroupInspectionResponse,
  ManagerAgentGroupPolicy,
  ManagerLoginResponse,
  ManagerMCPAuditsResponse,
  ManagerMCPMutationInput,
  ManagerMCPMutationResponse,
  ManagerMCPOwnerMutationInput,
  ManagerMCPStatusResponse,
  ManagerMCPTokenResponse,
  ManagerMCPTokenRevokeInput,
  ManagerMessagesResponse,
  ManagerRecentConversationsResponse,
  ManagerRuntimeWorkqueuesResponse,
  ManagerNetworkSummaryResponse,
  ManagerNodeOnboardingActionInput,
  ManagerNodeOnboardingPlanResponse,
  ManagerNodeOnboardingStartResponse,
  ManagerNodeOnboardingStatusResponse,
  ManagerNodeConfigResponse,
  ManagerNodeConfigDocument,
  ManagerNodeDetailResponse,
  ManagerNodeScaleInActionInput,
  ManagerNodeScaleInAdvanceResponse,
  ManagerNodeScaleInDrainResponse,
  ManagerNodeScaleInPlanResponse,
  ManagerNodeScaleInRemoveResponse,
  ManagerNodeScaleInStartResponse,
  ManagerNodeScaleInStatusResponse,
  ManagerNodeSlotMoveOutActionInput,
  ManagerNodeSlotMoveOutAdvanceResponse,
  ManagerNodeSlotMoveOutPlanResponse,
  ManagerNodesResponse,
  ManagerOverviewResponse,
  ManagerPermission,
  ManagerPermissionsResponse,
  ManagerWebhookConfigResponse,
  ManagerNodePluginsResponse,
  ManagerPlugin,
  ManagerPluginBindingMutationResponse,
  ManagerPluginBindingsResponse,
  ManagerPluginMutationResponse,
  ManagerUserDetailResponse,
  ManagerUsersResponse,
  ManagerSlotLeaderTransferBatchExecuteResponse,
  ManagerSlotLeaderTransferBatchPlanResponse,
  ManagerSlotLeaderTransferResponse,
  ManagerSlotLogsResponse,
  ManagerSlotRaftCompactResponse,
  ManagerSystemUsersResponse,
  ManagerSlotsResponse,
  ManagerTaskDetailResponse,
  ManagerTasksResponse,
  MessageListParams,
  RecentConversationsParams,
  RuntimeWorkqueueParams,
  MutateSystemUsersInput,
  MutateSystemUsersResponse,
  MutatePluginBindingInput,
  ExecuteSlotLeaderTransferBatchInput,
  PluginBindingListParams,
  SlotListParams,
  SlotLogListParams,
  ResetUserTokenInput,
  ResetUserTokenResponse,
  RealtimeMonitorCategory,
  RealtimeMonitorResponse,
  TransferSlotLeaderInput,
  SlotLeaderTransferBatchInput,
  AdvanceMessageRetentionInput,
  AdvanceMessageRetentionResponse,
  ApplicationLogListParams,
  BusinessChannelListParams,
  BusinessChannelMemberListKind,
  BusinessChannelMembersParams,
  BusinessChannelMembersResponse,
  ManagerBackupArchive,
  ManagerBackupArchiveDetail,
  ManagerBackupConfigureResult,
  ManagerBackupDashboard,
  ManagerBackupJob,
  ManagerBackupPlanInput,
  ManagerBackupRepositoryTestResult,
  ManagerRestoreInput,
  ManagerRestoreJob,
  ManagerApplicationLogEntriesResponse,
  ManagerApplicationLogSourcesResponse,
  ManagerBusinessChannelDetailResponse,
  ManagerBusinessChannelsResponse,
  MutateBusinessChannelMembersInput,
  MutateBusinessChannelMembersResponse,
  PromoteControllerVoterResponse,
  RepairChannelClusterLeaderInput,
  TransferChannelClusterLeaderInput,
  CreateBusinessChannelInput,
  UpdateAgentGroupPolicyInput,
  UpdateBusinessChannelInput,
  UserListParams,
} from "@/lib/manager-api.types"

export type ManagerAuthConfig = {
  getAccessToken: () => string
  onUnauthorized: () => void
}

export type ManagerLoginCredentials = {
  username: string
  password: string
}

export type ManagerSession = {
  username: string
  tokenType: string
  accessToken: string
  expiresAt: string
  permissions: ManagerPermission[]
}

type ManagerErrorResponse = {
  error?: string
  message?: string
  report?: unknown
  detail?: unknown
}

export class ManagerApiError extends Error {
  status: number
  error: string
  report?: unknown
  detail?: unknown

  constructor(
    status: number,
    error: string,
    message: string,
    report?: unknown,
    detail?: unknown,
  ) {
    super(message)
    this.name = "ManagerApiError"
    this.status = status
    this.error = error
    this.report = report
    this.detail = detail
  }
}

let authConfig: ManagerAuthConfig | null = null

export function configureManagerAuth(config: ManagerAuthConfig) {
  authConfig = config
}

export function resetManagerAuthConfig() {
  authConfig = null
}

function buildManagerUrl(path: string) {
  const base = getManagerApiBaseUrl()
  if (!base) {
    return path
  }

  return `${base}${path.startsWith("/") ? path : `/${path}`}`
}

async function parseManagerError(response: Response) {
  let payload: ManagerErrorResponse | null = null

  try {
    payload = (await response.json()) as ManagerErrorResponse
  } catch {
    payload = null
  }

  return new ManagerApiError(
    response.status,
    payload?.error ?? "request_failed",
    payload?.message ?? `Request failed with status ${response.status}`,
    payload?.report,
    payload?.detail,
  )
}

async function jsonManagerFetch<T>(path: string, init?: RequestInit): Promise<T> {
  const response = await managerFetch(path, init)
  return (await response.json()) as T
}

function buildChannelRuntimeMetaPath(params?: ChannelRuntimeMetaListParams) {
  const search = new URLSearchParams()
  if (typeof params?.nodeId === "number") {
    search.set("node_id", String(params.nodeId))
  }
  if (typeof params?.limit === "number") {
    search.set("limit", String(params.limit))
  }
  if (params?.cursor) {
    search.set("cursor", params.cursor)
  }
  if (params?.channelId) {
    search.set("channel_id", params.channelId)
  }
  if (typeof params?.includeMaxMessageSeq === "boolean") {
    search.set("include_max_message_seq", String(params.includeMaxMessageSeq))
  }

  const query = search.toString()
  return query ? `/manager/channel-runtime-meta?${query}` : "/manager/channel-runtime-meta"
}

function buildRuntimeWorkqueuesPath(params?: RuntimeWorkqueueParams) {
  const search = new URLSearchParams()
  if (params?.window) {
    search.set("window", params.window)
  }
  if (typeof params?.limit === "number") {
    search.set("limit", String(params.limit))
  }
  if (typeof params?.nodeId === "number") {
    search.set("node_id", String(params.nodeId))
  }

  const query = search.toString()
  return query ? `/manager/runtime/workqueues?${query}` : "/manager/runtime/workqueues"
}

function buildChannelClusterUnhealthyPath(params?: ChannelClusterUnhealthyParams) {
  const search = new URLSearchParams()
  if (typeof params?.limit === "number") {
    search.set("limit", String(params.limit))
  }
  if (params?.cursor) {
    search.set("cursor", params.cursor)
  }

  const query = search.toString()
  return query ? `/manager/channel-cluster/unhealthy?${query}` : "/manager/channel-cluster/unhealthy"
}

function buildConnectionListPath(params?: ConnectionListParams) {
  const search = new URLSearchParams()
  if (typeof params?.nodeId === "number") {
    search.set("node_id", String(params.nodeId))
  }
  if (typeof params?.limit === "number") {
    search.set("limit", String(params.limit))
  }
  if (params?.cursor) {
    search.set("cursor", params.cursor)
  }

  const query = search.toString()
  return query ? `/manager/connections?${query}` : "/manager/connections"
}

function buildConnectionDetailPath(sessionId: number, params?: ConnectionDetailParams) {
  const search = new URLSearchParams()
  if (typeof params?.nodeId === "number") {
    search.set("node_id", String(params.nodeId))
  }

  const query = search.toString()
  return query ? `/manager/connections/${sessionId}?${query}` : `/manager/connections/${sessionId}`
}

function buildDBInspectNodeSearch(params?: { nodeId?: number }) {
  const search = new URLSearchParams()
  if (typeof params?.nodeId === "number") {
    search.set("node_id", String(params.nodeId))
  }
  const query = search.toString()
  return query ? `?${query}` : ""
}

function buildPluginBindingsPath(params?: PluginBindingListParams) {
  const search = new URLSearchParams()
  if (params?.uid) {
    search.set("uid", params.uid)
  }
  if (params?.pluginNo) {
    search.set("plugin_no", params.pluginNo)
  }
  if (typeof params?.limit === "number") {
    search.set("limit", String(params.limit))
  }
  if (params?.cursor) {
    search.set("cursor", params.cursor)
  }

  const query = search.toString()
  return query ? `/manager/plugin-bindings?${query}` : "/manager/plugin-bindings"
}

function buildUsersPath(params?: UserListParams) {
  const search = new URLSearchParams()
  if (params?.keyword !== undefined) {
    search.set("keyword", params.keyword)
  }
  if (typeof params?.limit === "number") {
    search.set("limit", String(params.limit))
  }
  if (params?.cursor) {
    search.set("cursor", params.cursor)
  }

  const query = search.toString()
  return query ? `/manager/users?${query}` : "/manager/users"
}

function buildBusinessChannelsPath(params?: BusinessChannelListParams) {
  const search = new URLSearchParams()
  if (typeof params?.nodeId === "number") {
    search.set("node_id", String(params.nodeId))
  }
  if (typeof params?.type === "number") {
    search.set("type", String(params.type))
  }
  if (params?.keyword !== undefined) {
    search.set("keyword", params.keyword)
  }
  if (typeof params?.limit === "number") {
    search.set("limit", String(params.limit))
  }
  if (params?.cursor) {
    search.set("cursor", params.cursor)
  }

  const query = search.toString()
  return query ? `/manager/channels?${query}` : "/manager/channels"
}

function encodeBusinessChannelPathID(channelId: string) {
  return encodeURIComponent(encodeURIComponent(channelId))
}

function buildBusinessChannelMembersPath(
  channelType: number,
  channelId: string,
  listKind: BusinessChannelMemberListKind,
  params?: BusinessChannelMembersParams,
) {
  const search = new URLSearchParams()
  if (typeof params?.limit === "number") {
    search.set("limit", String(params.limit))
  }
  if (params?.cursor) {
    search.set("cursor", params.cursor)
  }
  if (params?.uid) {
    search.set("uid", params.uid)
  }
  const path = `/manager/channels/${channelType}/${encodeBusinessChannelPathID(channelId)}/${listKind}`
  const query = search.toString()
  return query ? `${path}?${query}` : path
}

function appendControllerTaskSearch(search: URLSearchParams, params?: ControllerTaskListParams | ControllerTaskAuditListParams) {
  if (params?.kind) {
    search.set("kind", params.kind)
  }
  if (params?.status) {
    search.set("status", params.status)
  }
  if (typeof params?.slotId === "number") {
    search.set("slot_id", String(params.slotId))
  }
  if (typeof params?.nodeId === "number") {
    search.set("node_id", String(params.nodeId))
  }
}

function buildControllerTasksPath(params?: ControllerTaskListParams) {
  const search = new URLSearchParams()
  appendControllerTaskSearch(search, params)
  if (typeof params?.limit === "number") {
    search.set("limit", String(params.limit))
  }
  const query = search.toString()
  return query ? `/manager/controller/tasks?${query}` : "/manager/controller/tasks"
}

function buildControllerTaskAuditsPath(params?: ControllerTaskAuditListParams) {
  const search = new URLSearchParams()
  appendControllerTaskSearch(search, params)
  if (params?.keyword !== undefined) {
    search.set("keyword", params.keyword)
  }
  if (typeof params?.limit === "number") {
    search.set("limit", String(params.limit))
  }
  const query = search.toString()
  return query ? `/manager/controller/task-audits?${query}` : "/manager/controller/task-audits"
}

function buildDistributedTasksPath(params?: DistributedTaskListParams) {
  const search = new URLSearchParams()
  if (params?.domain) {
    search.set("domain", params.domain)
  }
  if (params?.status) {
    search.set("status", params.status)
  }
  if (typeof params?.nodeId === "number") {
    search.set("node_id", String(params.nodeId))
  }
  if (params?.scope) {
    search.set("scope", params.scope)
  }
  if (params?.keyword !== undefined) {
    search.set("keyword", params.keyword)
  }
  if (typeof params?.limit === "number") {
    search.set("limit", String(params.limit))
  }
  if (params?.cursor) {
    search.set("cursor", params.cursor)
  }

  const query = search.toString()
  return query ? `/manager/distributed-tasks?${query}` : "/manager/distributed-tasks"
}

function buildMessageListPath(params: MessageListParams) {
  const search = new URLSearchParams()
  if (params.channelId) {
    search.set("channel_id", params.channelId)
  }
  if (typeof params.channelType === "number") {
    search.set("channel_type", String(params.channelType))
  }
  if (typeof params.limit === "number") {
    search.set("limit", String(params.limit))
  }
  if (params.cursor) {
    search.set("cursor", params.cursor)
  }
  if (params.messageId) {
    search.set("message_id", params.messageId)
  }
  if (params.clientMsgNo) {
    search.set("client_msg_no", params.clientMsgNo)
  }
  const query = search.toString()
  return query ? `/manager/messages?${query}` : "/manager/messages"
}

function buildRecentConversationsPath(params: RecentConversationsParams) {
  const search = new URLSearchParams()
  search.set("uid", params.uid)
  if (typeof params.limit === "number") {
    search.set("limit", String(params.limit))
  }
  if (typeof params.msgCount === "number") {
    search.set("msg_count", String(params.msgCount))
  }
  if (typeof params.onlyUnread === "boolean") {
    search.set("only_unread", String(params.onlyUnread))
  }
  return `/manager/conversations?${search.toString()}`
}

function applyDiagnosticsCommonParams(search: URLSearchParams, params?: DiagnosticsCommonParams) {
  if (typeof params?.nodeId === "number") {
    search.set("node_id", String(params.nodeId))
  }
  if (typeof params?.limit === "number") {
    search.set("limit", String(params.limit))
  }
}

export async function managerFetch(path: string, init?: RequestInit) {
  const headers = new Headers(init?.headers)
  if (!headers.has("Accept")) {
    headers.set("Accept", "application/json")
  }

  if (init?.body && !headers.has("Content-Type")) {
    headers.set("Content-Type", "application/json")
  }

  const token = authConfig?.getAccessToken()?.trim()
  if (token) {
    headers.set("Authorization", `Bearer ${token}`)
  }

  const response = await fetch(buildManagerUrl(path), {
    ...init,
    headers,
  })

  if (!response.ok) {
    const error = await parseManagerError(response)
    if (response.status === 401) {
      authConfig?.onUnauthorized()
    }
    throw error
  }

  return response
}

export function getManagerAuthStatus(init?: RequestInit): Promise<{ auth_enabled: boolean }> {
  return jsonManagerFetch("/manager/auth-status", { ...init, cache: "no-store" })
}

export type ManagerLoginInfo = {
  guest?: ManagerLoginCredentials
}

export function getManagerLoginInfo(init?: RequestInit): Promise<ManagerLoginInfo> {
  return jsonManagerFetch<ManagerLoginInfo>("/manager/login", { ...init, cache: "no-store" })
}

export async function loginManager(credentials: ManagerLoginCredentials): Promise<ManagerSession> {
  const payload = await jsonManagerFetch<ManagerLoginResponse>("/manager/login", {
    method: "POST",
    body: JSON.stringify(credentials),
  })

  return {
    username: payload.username,
    tokenType: payload.token_type,
    accessToken: payload.access_token,
    expiresAt: payload.expires_at,
    permissions: payload.permissions,
  }
}

function buildOverviewSlotAnomaly(slot: ManagerSlotsResponse["items"][number]) {
  return {
    slot_id: slot.slot_id,
    quorum: slot.state.quorum,
    sync: slot.state.sync,
    leader_id: slot.runtime.leader_id ?? 0,
    desired_peers: slot.assignment.desired_peers,
    current_peers: slot.runtime.current_peers,
    last_report_at: slot.runtime.last_report_at,
  }
}

function buildOverviewTaskAnomaly(task: ManagerControllerTask) {
  return {
    slot_id: task.slot_id,
    kind: task.kind,
    step: task.step,
    status: task.status,
    source_node: task.source_node,
    target_node: task.target_node,
    attempt: task.attempt,
    next_run_at: null,
    last_error: task.last_error,
  }
}

function buildManagerOverview(
  nodes: ManagerNodesResponse,
  slots: ManagerSlotsResponse,
  pendingTasks: ManagerControllerTasksResponse,
  runningTasks: ManagerControllerTasksResponse,
  failedTasks: ManagerControllerTasksResponse,
): ManagerOverviewResponse {
  const quorumLostSlots = slots.items.filter((slot) => slot.state.quorum === "lost")
  const unreportedSlots = slots.items.filter((slot) => slot.state.sync === "unreported")
  const leaderMissingSlots = slots.items.filter(
    (slot) => slot.state.sync !== "unreported" && (slot.runtime.leader_id ?? 0) <= 0,
  )
  const syncMismatchSlots = slots.items.filter((slot) => slot.state.sync === "mismatch")
  const epochLagSlots = slots.items.filter(
    (slot) => slot.runtime.observed_config_epoch > 0 &&
      slot.runtime.observed_config_epoch < slot.assignment.config_epoch,
  )
  const epochLagSlotIds = new Set(epochLagSlots.map((slot) => slot.slot_id))
  const readySlots = slots.items.filter(
    (slot) => slot.state.quorum === "ready" &&
      slot.state.sync === "matched" &&
      (slot.runtime.leader_id ?? 0) > 0 &&
      !epochLagSlotIds.has(slot.slot_id),
  )
  const nodeCount = (status: string) => nodes.items.filter((node) => node.status === status).length
  const drainingNodes = nodes.items.filter(
    (node) => node.runtime?.draining === true || node.membership?.join_state === "leaving",
  )

  return {
    generated_at: new Date().toISOString(),
    cluster: { controller_leader_id: nodes.controller_leader_id },
    nodes: {
      total: nodes.total,
      alive: nodeCount("alive"),
      suspect: nodeCount("suspect"),
      dead: nodeCount("dead"),
      draining: drainingNodes.length,
    },
    slots: {
      total: slots.total,
      ready: readySlots.length,
      quorum_lost: quorumLostSlots.length,
      leader_missing: leaderMissingSlots.length,
      unreported: unreportedSlots.length,
      peer_mismatch: syncMismatchSlots.length,
      epoch_lag: epochLagSlots.length,
    },
    tasks: {
      total: pendingTasks.total + runningTasks.total + failedTasks.total,
      pending: pendingTasks.total,
      running: runningTasks.total,
      failed: failedTasks.total,
    },
    anomalies: {
      slots: {
        quorum_lost: {
          count: quorumLostSlots.length,
          items: quorumLostSlots.map(buildOverviewSlotAnomaly),
        },
        leader_missing: {
          count: leaderMissingSlots.length,
          items: leaderMissingSlots.map(buildOverviewSlotAnomaly),
        },
        sync_mismatch: {
          count: syncMismatchSlots.length,
          items: syncMismatchSlots.map(buildOverviewSlotAnomaly),
        },
      },
      tasks: {
        failed: {
          count: failedTasks.total,
          items: failedTasks.items.map(buildOverviewTaskAnomaly),
        },
      },
    },
  }
}

/** Builds the dashboard overview from the bounded manager resources exposed by the server. */
export async function getOverview(init?: RequestInit) {
  const [nodes, slots, pendingTasks, runningTasks, failedTasks] = await Promise.all([
    jsonManagerFetch<ManagerNodesResponse>("/manager/nodes", init),
    jsonManagerFetch<ManagerSlotsResponse>("/manager/slots", init),
    jsonManagerFetch<ManagerControllerTasksResponse>(buildControllerTasksPath({ status: "pending", limit: 500 }), init),
    jsonManagerFetch<ManagerControllerTasksResponse>(buildControllerTasksPath({ status: "running", limit: 500 }), init),
    jsonManagerFetch<ManagerControllerTasksResponse>(buildControllerTasksPath({ status: "failed", limit: 500 }), init),
  ])

  return buildManagerOverview(nodes, slots, pendingTasks, runningTasks, failedTasks)
}

export function getPermissions() {
  return jsonManagerFetch<ManagerPermissionsResponse>("/manager/permissions")
}

export function getMCPStatus() {
  return jsonManagerFetch<ManagerMCPStatusResponse>("/manager/mcp")
}

export function getMCPAudits(limit = 200) {
  return jsonManagerFetch<ManagerMCPAuditsResponse>(`/manager/mcp/audits?limit=${limit}`)
}

function mcpMutationInit(input: ManagerMCPMutationInput, method: string, body: Record<string, unknown>) {
  return {
    method,
    headers: { "Idempotency-Key": input.idempotencyKey },
    body: JSON.stringify({ expected_revision: input.expectedRevision, ...body }),
  }
}

export function createMCPToken(input: ManagerMCPMutationInput) {
  return jsonManagerFetch<ManagerMCPTokenResponse>(
    "/manager/mcp/tokens",
    mcpMutationInit(input, "POST", {}),
  )
}

export function revokeMCPToken(input: ManagerMCPTokenRevokeInput) {
  return jsonManagerFetch<ManagerMCPMutationResponse>(
    `/manager/mcp/tokens/${encodeURIComponent(input.credentialId)}`,
    mcpMutationInit(input, "DELETE", {}),
  )
}

export function setMCPOwner(input: ManagerMCPOwnerMutationInput) {
  return jsonManagerFetch<ManagerMCPMutationResponse>(
    "/manager/mcp/owner",
    mcpMutationInit(input, "PUT", { owner_node_id: input.ownerNodeId }),
  )
}

export function startMCP(input: ManagerMCPMutationInput) {
  return jsonManagerFetch<ManagerMCPMutationResponse>(
    "/manager/mcp/start",
    mcpMutationInit(input, "POST", {}),
  )
}

export function stopMCP(input: ManagerMCPMutationInput) {
  return jsonManagerFetch<ManagerMCPMutationResponse>(
    "/manager/mcp/stop",
    mcpMutationInit(input, "POST", {}),
  )
}

export function getWebhookConfig() {
  return jsonManagerFetch<ManagerWebhookConfigResponse>("/manager/webhooks/config")
}

export function getDBInspectTables(params?: { nodeId?: number }) {
  return jsonManagerFetch<ManagerDBInspectTablesResponse>(
    `/manager/db/inspect/tables${buildDBInspectNodeSearch(params)}`,
  )
}

export function getDBInspectTable(domain: string, table: string, params?: { nodeId?: number }) {
  return jsonManagerFetch<ManagerDBInspectDescribeResponse>(
    `/manager/db/inspect/tables/${encodeURIComponent(domain)}/${encodeURIComponent(table)}${buildDBInspectNodeSearch(params)}`,
  )
}

export function queryDBInspect(input: ManagerDBInspectQueryInput) {
  return jsonManagerFetch<ManagerDBInspectQueryResponse>("/manager/db/inspect/query", {
    method: "POST",
    body: JSON.stringify(input),
  })
}

export function getNetworkSummary() {
  return jsonManagerFetch<ManagerNetworkSummaryResponse>("/manager/network/summary")
}

export function getRealtimeMonitor(params?: { window?: string; step?: string; nodeId?: number; category?: RealtimeMonitorCategory }) {
  const search = new URLSearchParams()
  if (params?.window) search.set("window", params.window)
  if (params?.step) search.set("step", params.step)
  if (typeof params?.nodeId === "number") search.set("node_id", String(params.nodeId))
  if (params?.category) search.set("category", params.category)
  const query = search.toString()
  return jsonManagerFetch<RealtimeMonitorResponse>(`/manager/realtime-monitor${query ? `?${query}` : ""}`)
}

export function getNodes(init?: RequestInit) {
  return jsonManagerFetch<ManagerNodesResponse>("/manager/nodes", init)
}

export function getNode(nodeId: number) {
  return jsonManagerFetch<ManagerNodeDetailResponse>(`/manager/nodes/${nodeId}`)
}

export function getNodeConfig(nodeId: number) {
  return jsonManagerFetch<ManagerNodeConfigResponse>(
    `/manager/nodes/${encodeURIComponent(String(nodeId))}/config`,
  )
}

export function getNodePlugins(nodeId: number) {
  return jsonManagerFetch<ManagerNodePluginsResponse>(`/manager/nodes/${nodeId}/plugins`)
}

export function getNodePlugin(nodeId: number, pluginNo: string) {
  return jsonManagerFetch<ManagerPlugin>(`/manager/nodes/${nodeId}/plugins/${encodeURIComponent(pluginNo)}`)
}

export function promoteControllerVoter(nodeId: number, expectedRevision?: number) {
  const body = typeof expectedRevision === "number" ? { expected_revision: expectedRevision } : {}
  return jsonManagerFetch<PromoteControllerVoterResponse>(`/manager/nodes/${nodeId}/controller-voter/promote`, {
    method: "POST",
    body: JSON.stringify(body),
  })
}

export function updateNodePluginConfig(nodeId: number, pluginNo: string, config: Record<string, unknown>) {
  return jsonManagerFetch<ManagerPluginMutationResponse>(
    `/manager/nodes/${nodeId}/plugins/${encodeURIComponent(pluginNo)}/config`,
    {
      method: "PUT",
      body: JSON.stringify(config),
    },
  )
}

export function restartNodePlugin(nodeId: number, pluginNo: string) {
  return jsonManagerFetch<ManagerPluginMutationResponse>(
    `/manager/nodes/${nodeId}/plugins/${encodeURIComponent(pluginNo)}/restart`,
    {
      method: "POST",
    },
  )
}

export async function deleteNodePlugin(nodeId: number, pluginNo: string) {
  await managerFetch(`/manager/nodes/${nodeId}/plugins/${encodeURIComponent(pluginNo)}`, {
    method: "DELETE",
  })
}

function buildNodeLifecycleMoveBody(input: { maxSlotMoves?: number } = {}) {
  return JSON.stringify({
    max_slot_moves: input.maxSlotMoves,
  })
}

function buildDynamicNodeDiagnosticsPath(nodeId: number, limits?: ManagerDynamicNodeDiagnosticsLimits) {
  const search = new URLSearchParams()
  if (typeof limits?.taskLimit === "number") {
    search.set("task_limit", String(limits.taskLimit))
  }
  if (typeof limits?.auditLimit === "number") {
    search.set("audit_limit", String(limits.auditLimit))
  }
  if (typeof limits?.slotLimit === "number") {
    search.set("slot_limit", String(limits.slotLimit))
  }
  const query = search.toString()
  return `/manager/nodes/${nodeId}/diagnostics${query ? `?${query}` : ""}`
}

export function joinNode(input: ManagerJoinNodeInput) {
  return jsonManagerFetch<ManagerJoinNodeResponse>("/manager/nodes/join", {
    method: "POST",
    body: JSON.stringify({
      node_id: input.nodeId,
      name: input.name ?? "",
      addr: input.addr,
      capacity_weight: input.capacityWeight,
    }),
  })
}

export function activateNode(nodeId: number) {
  return jsonManagerFetch<ManagerActivateNodeResponse>(`/manager/nodes/${nodeId}/activate`, {
    method: "POST",
  })
}

export function planNodeOnboarding(nodeId: number, input: ManagerNodeOnboardingActionInput = {}) {
  return jsonManagerFetch<ManagerNodeOnboardingPlanResponse>(`/manager/nodes/${nodeId}/onboarding/plan`, {
    method: "POST",
    body: buildNodeLifecycleMoveBody(input),
  })
}

export function startNodeOnboarding(nodeId: number, input: ManagerNodeOnboardingActionInput = {}) {
  return jsonManagerFetch<ManagerNodeOnboardingStartResponse>(`/manager/nodes/${nodeId}/onboarding/start`, {
    method: "POST",
    body: buildNodeLifecycleMoveBody(input),
  })
}

export function getNodeOnboardingStatus(nodeId: number) {
  return jsonManagerFetch<ManagerNodeOnboardingStatusResponse>(`/manager/nodes/${nodeId}/onboarding/status`)
}

export function advanceNodeOnboarding(nodeId: number, input: ManagerNodeOnboardingActionInput = {}) {
  return jsonManagerFetch<ManagerNodeOnboardingStartResponse>(`/manager/nodes/${nodeId}/onboarding/advance`, {
    method: "POST",
    body: buildNodeLifecycleMoveBody(input),
  })
}

export function setNodeScaleInDrain(nodeId: number, input: { draining: boolean }) {
  return jsonManagerFetch<ManagerNodeScaleInDrainResponse>(`/manager/nodes/${nodeId}/scale-in/drain`, {
    method: "POST",
    body: JSON.stringify({ draining: input.draining }),
  })
}

export function removeNodeAfterScaleIn(nodeId: number) {
  return jsonManagerFetch<ManagerNodeScaleInRemoveResponse>(`/manager/nodes/${nodeId}/scale-in/remove`, {
    method: "POST",
  })
}

export function getDynamicNodeDiagnostics(nodeId: number, limits?: ManagerDynamicNodeDiagnosticsLimits) {
  return jsonManagerFetch<ManagerDynamicNodeDiagnosticsResponse>(buildDynamicNodeDiagnosticsPath(nodeId, limits))
}

export function planNodeScaleIn(nodeId: number, input: ManagerNodeScaleInActionInput = {}) {
  return jsonManagerFetch<ManagerNodeScaleInPlanResponse>(`/manager/nodes/${nodeId}/scale-in/plan`, {
    method: "POST",
    body: buildNodeLifecycleMoveBody(input),
  })
}

export function startNodeScaleIn(nodeId: number) {
  return jsonManagerFetch<ManagerNodeScaleInStartResponse>(`/manager/nodes/${nodeId}/scale-in/start`, {
    method: "POST",
  })
}

export function getNodeScaleInStatus(nodeId: number) {
  return jsonManagerFetch<ManagerNodeScaleInStatusResponse>(`/manager/nodes/${nodeId}/scale-in/status`)
}

export function advanceNodeScaleIn(nodeId: number, input: ManagerNodeScaleInActionInput = {}) {
  return jsonManagerFetch<ManagerNodeScaleInAdvanceResponse>(`/manager/nodes/${nodeId}/scale-in/advance`, {
    method: "POST",
    body: buildNodeLifecycleMoveBody(input),
  })
}

export function planNodeSlotMoveOut(nodeId: number, input: ManagerNodeSlotMoveOutActionInput = {}) {
  return jsonManagerFetch<ManagerNodeSlotMoveOutPlanResponse>(`/manager/nodes/${nodeId}/slot-move-out/plan`, {
    method: "POST",
    body: buildNodeLifecycleMoveBody(input),
  })
}

export function advanceNodeSlotMoveOut(nodeId: number, input: ManagerNodeSlotMoveOutActionInput = {}) {
  return jsonManagerFetch<ManagerNodeSlotMoveOutAdvanceResponse>(`/manager/nodes/${nodeId}/slot-move-out/advance`, {
    method: "POST",
    body: buildNodeLifecycleMoveBody(input),
  })
}

export function getSlots(params: SlotListParams = {}) {
  const search = new URLSearchParams()
  if (params.nodeId) {
    search.set("node_id", String(params.nodeId))
  }
  const query = search.toString()
  return jsonManagerFetch<ManagerSlotsResponse>(`/manager/slots${query ? `?${query}` : ""}`)
}

function buildLogListSearch(params: { nodeId: number; limit?: number; cursor?: number }) {
  const search = new URLSearchParams()
  search.set("node_id", String(params.nodeId))
  if (typeof params.limit === "number") {
    search.set("limit", String(params.limit))
  }
  if (typeof params.cursor === "number") {
    search.set("cursor", String(params.cursor))
  }
  return search
}

function buildApplicationLogEntriesPath(path: string, params: ApplicationLogListParams) {
  const search = new URLSearchParams()
  search.set("node_id", String(params.nodeId))
  if (params.source) {
    search.set("source", params.source)
  }
  if (typeof params.limit === "number") {
    search.set("limit", String(params.limit))
  }
  if (params.cursor) {
    search.set("cursor", params.cursor)
  }
  if (params.keyword) {
    search.set("keyword", params.keyword)
  }
  if (params.levels?.length) {
    search.set("levels", params.levels.join(","))
  }
  return `${path}?${search.toString()}`
}

export function getSlotLogs(slotId: number, params: SlotLogListParams) {
  const search = buildLogListSearch(params)
  return jsonManagerFetch<ManagerSlotLogsResponse>(`/manager/slots/${slotId}/logs?${search.toString()}`)
}

export function compactSlotRaftLogOnNode(nodeId: number, slotId: number) {
  return jsonManagerFetch<ManagerSlotRaftCompactResponse>(`/manager/nodes/${nodeId}/slots/${slotId}/compact`, {
    method: "POST",
  })
}

export function getControllerLogs(params: ControllerLogListParams) {
  const search = buildLogListSearch(params)
  return jsonManagerFetch<ManagerControllerLogsResponse>(`/manager/controller/logs?${search.toString()}`)
}

export function getApplicationLogSources(nodeId: number) {
  return jsonManagerFetch<ManagerApplicationLogSourcesResponse>(`/manager/app-logs/sources?node_id=${nodeId}`)
}

export function getApplicationLogEntries(params: ApplicationLogListParams) {
  return jsonManagerFetch<ManagerApplicationLogEntriesResponse>(
    buildApplicationLogEntriesPath("/manager/app-logs", params),
  )
}

export function streamApplicationLogEntries(params: ApplicationLogListParams) {
  return managerFetch(buildApplicationLogEntriesPath("/manager/app-logs/stream", params), {
    headers: { Accept: "application/x-ndjson" },
  })
}

export function getControllerRaftStatus(nodeId: number) {
  return jsonManagerFetch<ManagerControllerRaftStatusResponse>(`/manager/nodes/${nodeId}/controller-raft`)
}

export function compactControllerRaftLogs() {
  return jsonManagerFetch<ManagerControllerRaftCompactResponse>("/manager/controller-raft/compact", {
    method: "POST",
  })
}

export function compactControllerRaftLogOnNode(nodeId: number) {
  return jsonManagerFetch<ManagerControllerRaftCompactResponse>(`/manager/nodes/${nodeId}/controller-raft/compact`, {
    method: "POST",
  })
}

function slotLeaderTransferBatchBody(input: SlotLeaderTransferBatchInput) {
  return {
    source_node_id: input.sourceNodeId,
    target_node_id: input.targetNodeId ?? 0,
    slot_ids: input.slotIds ?? [],
    max_tasks: input.maxTasks ?? 0,
    target_policy: input.targetPolicy ?? "",
  }
}

export function transferSlotLeader(slotId: number, input: TransferSlotLeaderInput) {
  return jsonManagerFetch<ManagerSlotLeaderTransferResponse>(`/manager/slots/${slotId}/leader-transfer`, {
    method: "POST",
    body: JSON.stringify({ target_node: input.targetNodeId }),
  })
}

export function planSlotLeaderTransfers(input: SlotLeaderTransferBatchInput) {
  return jsonManagerFetch<ManagerSlotLeaderTransferBatchPlanResponse>("/manager/slots/leader-transfer-plan", {
    method: "POST",
    body: JSON.stringify(slotLeaderTransferBatchBody(input)),
  })
}

export function executeSlotLeaderTransferBatch(input: ExecuteSlotLeaderTransferBatchInput) {
  return jsonManagerFetch<ManagerSlotLeaderTransferBatchExecuteResponse>("/manager/slots/leader-transfer-batch", {
    method: "POST",
    body: JSON.stringify({
      ...slotLeaderTransferBatchBody(input),
      state_revision: input.stateRevision,
      plan_id: input.planId,
    }),
  })
}

export function getTasks() {
  return jsonManagerFetch<ManagerTasksResponse>("/manager/tasks")
}

export function getTask(slotId: number) {
  return jsonManagerFetch<ManagerTaskDetailResponse>(`/manager/tasks/${slotId}`)
}

export function getControllerTasks(params?: ControllerTaskListParams) {
  return jsonManagerFetch<ManagerControllerTasksResponse>(buildControllerTasksPath(params))
}

export function getControllerTask(taskId: string) {
  return jsonManagerFetch<ManagerControllerTask>(`/manager/controller/tasks/${encodeURIComponent(taskId)}`)
}

export function getControllerTaskAudits(params?: ControllerTaskAuditListParams) {
  return jsonManagerFetch<ManagerControllerTaskAuditsResponse>(buildControllerTaskAuditsPath(params))
}

export function getControllerTaskAuditEvents(taskId: string) {
  return jsonManagerFetch<ManagerControllerTaskAuditEventsResponse>(
    `/manager/controller/task-audits/${encodeURIComponent(taskId)}/events`,
  )
}

export function getDistributedTasksSummary() {
  return jsonManagerFetch<ManagerDistributedTasksSummaryResponse>("/manager/distributed-tasks/summary")
}

export function getDistributedTasks(params?: DistributedTaskListParams) {
  return jsonManagerFetch<ManagerDistributedTasksResponse>(buildDistributedTasksPath(params))
}

export function getDistributedTask(domain: ManagerDistributedTaskDomain, id: string) {
  return jsonManagerFetch<ManagerDistributedTaskDetailResponse>(
    `/manager/distributed-tasks/${domain}/${encodeURIComponent(id)}`,
  )
}

export function getConnections(params?: ConnectionListParams) {
  return jsonManagerFetch<ManagerConnectionsResponse>(buildConnectionListPath(params))
}

export function getConnection(sessionId: number, params?: ConnectionDetailParams) {
  return jsonManagerFetch<ManagerConnectionDetailResponse>(buildConnectionDetailPath(sessionId, params))
}

export function getUsers(params?: UserListParams) {
  return jsonManagerFetch<ManagerUsersResponse>(buildUsersPath(params))
}

export function getUser(uid: string) {
  return jsonManagerFetch<ManagerUserDetailResponse>(`/manager/users/${encodeURIComponent(uid)}`)
}

export function kickUser(uid: string, input: KickUserInput) {
  return jsonManagerFetch<KickUserResponse>(`/manager/users/${encodeURIComponent(uid)}/kick`, {
    method: "POST",
    body: JSON.stringify({ device_flag: input.deviceFlag }),
  })
}

export function resetUserToken(uid: string, input: ResetUserTokenInput) {
  return jsonManagerFetch<ResetUserTokenResponse>(`/manager/users/${encodeURIComponent(uid)}/token/reset`, {
    method: "POST",
    body: JSON.stringify({
      device_flag: input.deviceFlag,
      device_level: input.deviceLevel,
      token: input.token,
    }),
  })
}

export function getSystemUsers() {
  return jsonManagerFetch<ManagerSystemUsersResponse>("/manager/system-users")
}

export function addSystemUsers(input: MutateSystemUsersInput) {
  return jsonManagerFetch<MutateSystemUsersResponse>("/manager/system-users/add", {
    method: "POST",
    body: JSON.stringify({ uids: input.uids }),
  })
}

export function removeSystemUsers(input: MutateSystemUsersInput) {
  return jsonManagerFetch<MutateSystemUsersResponse>("/manager/system-users/remove", {
    method: "POST",
    body: JSON.stringify({ uids: input.uids }),
  })
}

export function getPluginBindings(params?: PluginBindingListParams) {
  return jsonManagerFetch<ManagerPluginBindingsResponse>(buildPluginBindingsPath(params))
}

export function createPluginBinding(input: MutatePluginBindingInput) {
  return jsonManagerFetch<ManagerPluginBindingMutationResponse>("/manager/plugin-bindings", {
    method: "POST",
    body: JSON.stringify({ uid: input.uid, plugin_no: input.pluginNo }),
  })
}

export function deletePluginBinding(input: MutatePluginBindingInput) {
  return jsonManagerFetch<ManagerPluginBindingMutationResponse>("/manager/plugin-bindings", {
    method: "DELETE",
    body: JSON.stringify({ uid: input.uid, plugin_no: input.pluginNo }),
  })
}

export function getBusinessChannels(params?: BusinessChannelListParams) {
  return jsonManagerFetch<ManagerBusinessChannelsResponse>(buildBusinessChannelsPath(params))
}

export function getBusinessChannel(channelType: number, channelId: string) {
  return jsonManagerFetch<ManagerBusinessChannelDetailResponse>(
    `/manager/channels/${channelType}/${encodeBusinessChannelPathID(channelId)}`,
  )
}

export function createBusinessChannel(input: CreateBusinessChannelInput) {
  return jsonManagerFetch<ManagerBusinessChannelDetailResponse>("/manager/channels", {
    method: "POST",
    body: JSON.stringify({
      channel_id: input.channelId,
      channel_type: input.channelType,
      ban: input.ban,
      disband: input.disband,
      send_ban: input.sendBan,
    }),
  })
}

export function updateBusinessChannel(
  channelType: number,
  channelId: string,
  input: UpdateBusinessChannelInput,
) {
  return jsonManagerFetch<ManagerBusinessChannelDetailResponse>(
    `/manager/channels/${channelType}/${encodeBusinessChannelPathID(channelId)}`,
    {
      method: "PATCH",
      body: JSON.stringify({
        ban: input.ban,
        disband: input.disband,
        send_ban: input.sendBan,
      }),
    },
  )
}

export function getBusinessChannelMembers(
  channelType: number,
  channelId: string,
  listKind: BusinessChannelMemberListKind,
  params?: BusinessChannelMembersParams,
) {
  return jsonManagerFetch<BusinessChannelMembersResponse>(
    buildBusinessChannelMembersPath(channelType, channelId, listKind, params),
  )
}

export function addBusinessChannelMembers(
  channelType: number,
  channelId: string,
  listKind: BusinessChannelMemberListKind,
  input: MutateBusinessChannelMembersInput,
) {
  return jsonManagerFetch<MutateBusinessChannelMembersResponse>(
    `/manager/channels/${channelType}/${encodeBusinessChannelPathID(channelId)}/${listKind}/add`,
    {
      method: "POST",
      body: JSON.stringify({ uids: input.uids }),
    },
  )
}

export function removeBusinessChannelMembers(
  channelType: number,
  channelId: string,
  listKind: BusinessChannelMemberListKind,
  input: MutateBusinessChannelMembersInput,
) {
  return jsonManagerFetch<MutateBusinessChannelMembersResponse>(
    `/manager/channels/${channelType}/${encodeBusinessChannelPathID(channelId)}/${listKind}/remove`,
    {
      method: "POST",
      body: JSON.stringify({ uids: input.uids }),
    },
  )
}

export function getAgentGroupInspection(channelId: string, threadRootMessageId?: string) {
  const params = new URLSearchParams()
  const root = threadRootMessageId?.trim()
  if (root) {
    params.set("thread_root_message_id", root)
  }
  const suffix = params.toString() ? `?${params.toString()}` : ""
  return jsonManagerFetch<ManagerAgentGroupInspectionResponse>(
    `/manager/channels/12/${encodeBusinessChannelPathID(channelId)}/agent-group${suffix}`,
  )
}

export function updateAgentGroupPolicy(channelId: string, input: UpdateAgentGroupPolicyInput) {
  return jsonManagerFetch<ManagerAgentGroupPolicy>(
    `/manager/channels/12/${encodeBusinessChannelPathID(channelId)}/agent-group/policy`,
    {
      method: "PATCH",
      body: JSON.stringify({
        ...(input.maxConsecutiveAgentTurns !== undefined
          ? { max_consecutive_agent_turns: input.maxConsecutiveAgentTurns }
          : {}),
        ...(input.maxHopDepth !== undefined ? { max_hop_depth: input.maxHopDepth } : {}),
      }),
    },
  )
}

export function updateAgentGroupMemberAttributes(channelId: string, updates: AgentGroupMemberAttrPatchInput[]) {
  return jsonManagerFetch<{ ok: boolean }>(
    `/manager/channels/12/${encodeBusinessChannelPathID(channelId)}/agent-group/member-attributes`,
    {
      method: "POST",
      body: JSON.stringify({ updates }),
    },
  )
}

export function addAgentGroupMembers(channelId: string, memberSpecs: AgentGroupMemberSpecInput[]) {
  return jsonManagerFetch<MutateBusinessChannelMembersResponse>(
    `/manager/channels/12/${encodeBusinessChannelPathID(channelId)}/agent-group/members/add`,
    {
      method: "POST",
      body: JSON.stringify({ member_specs: memberSpecs }),
    },
  )
}

export function getMessages(params: MessageListParams) {
  return jsonManagerFetch<ManagerMessagesResponse>(buildMessageListPath(params))
}

export function getRecentConversations(params: RecentConversationsParams) {
  return jsonManagerFetch<ManagerRecentConversationsResponse>(buildRecentConversationsPath(params))
}

export function advanceMessageRetention(input: AdvanceMessageRetentionInput) {
  return jsonManagerFetch<AdvanceMessageRetentionResponse>("/manager/messages/retention", {
    method: "POST",
    body: JSON.stringify({
      channel_id: input.channelId,
      channel_type: input.channelType,
      through_seq: input.throughSeq,
      dry_run: input.dryRun,
    }),
  })
}

export function getDiagnosticsTrace(traceId: string, params?: DiagnosticsCommonParams) {
  const search = new URLSearchParams()
  applyDiagnosticsCommonParams(search, params)
  const query = search.toString()
  const path = `/manager/diagnostics/trace/${encodeURIComponent(traceId)}`
  return jsonManagerFetch<ManagerDiagnosticsResponse>(query ? `${path}?${query}` : path)
}

export function getDiagnosticsMessage(params: DiagnosticsMessageParams) {
  const hasClientSelector = Boolean(params.clientMsgNo)
  const hasChannelSelector = Boolean(params.channelKey) || typeof params.messageSeq === "number"
  if (hasClientSelector === hasChannelSelector || (hasChannelSelector && (!params.channelKey || typeof params.messageSeq !== "number"))) {
    return Promise.reject(new Error("diagnostics message selector must be either clientMsgNo or channelKey plus messageSeq"))
  }

  const search = new URLSearchParams()
  if (params.clientMsgNo) {
    search.set("client_msg_no", params.clientMsgNo)
  }
  if (params.channelKey) {
    search.set("channel_key", params.channelKey)
  }
  if (typeof params.messageSeq === "number") {
    search.set("message_seq", String(params.messageSeq))
  }
  applyDiagnosticsCommonParams(search, params)
  return jsonManagerFetch<ManagerDiagnosticsResponse>(`/manager/diagnostics/message?${search.toString()}`)
}

export function getDiagnosticsEvents(params?: DiagnosticsEventsParams) {
  const search = new URLSearchParams()
  applyDiagnosticsCommonParams(search, params)
  if (params?.stage) {
    search.set("stage", params.stage)
  }
  if (params?.result) {
    search.set("result", params.result)
  }
  if (params?.uid) {
    search.set("uid", params.uid)
  }
  if (params?.channelKey) {
    search.set("channel_key", params.channelKey)
  }
  const query = search.toString()
  return jsonManagerFetch<ManagerDiagnosticsResponse>(query ? `/manager/diagnostics/events?${query}` : "/manager/diagnostics/events")
}

export function listDiagnosticsTrackingRules() {
  return jsonManagerFetch<ManagerDiagnosticsTrackingListResponse>("/manager/diagnostics/tracking-rules")
}

export function createDiagnosticsTrackingRule(input: CreateDiagnosticsTrackingRuleInput) {
  const body = input.target === "sender_uid"
    ? {
        target: input.target,
        uid: input.uid,
        ttl_seconds: input.ttlSeconds,
        sample_rate: input.sampleRate ?? 1,
      }
    : {
        target: input.target,
        channel_id: input.channelId,
        channel_type: input.channelType,
        ttl_seconds: input.ttlSeconds,
        sample_rate: input.sampleRate ?? 1,
      }

  return jsonManagerFetch<ManagerDiagnosticsTrackingMutationResponse>("/manager/diagnostics/tracking-rules", {
    method: "POST",
    body: JSON.stringify(body),
  })
}

export function deleteDiagnosticsTrackingRule(ruleId: string) {
  return jsonManagerFetch<ManagerDiagnosticsTrackingDeleteResponse>(
    `/manager/diagnostics/tracking-rules/${encodeURIComponent(ruleId)}`,
    { method: "DELETE" },
  )
}

export function getChannelRuntimeMeta(params?: ChannelRuntimeMetaListParams) {
  return jsonManagerFetch<ManagerChannelRuntimeMetaListResponse>(buildChannelRuntimeMetaPath(params))
}

export function getChannelRuntimeMetaDetail(channelType: number, channelId: string) {
  return jsonManagerFetch<ManagerChannelRuntimeMetaDetailResponse>(
    `/manager/channel-runtime-meta/${channelType}/${encodeURIComponent(channelId)}`,
  )
}

export function getRuntimeWorkqueues(params?: RuntimeWorkqueueParams) {
  return jsonManagerFetch<ManagerRuntimeWorkqueuesResponse>(buildRuntimeWorkqueuesPath(params))
}

export function getChannelClusterSummary() {
  return jsonManagerFetch<ManagerChannelClusterSummaryResponse>("/manager/channel-cluster/summary")
}

export function getChannelClusterUnhealthy(params?: ChannelClusterUnhealthyParams) {
  return jsonManagerFetch<ManagerChannelClusterUnhealthyResponse>(buildChannelClusterUnhealthyPath(params))
}

export function getChannelClusterReplicas(channelType: number, channelId: string) {
  return jsonManagerFetch<ManagerChannelClusterReplicaDetailResponse>(
    `/manager/channel-cluster/${channelType}/${encodeURIComponent(channelId)}/replicas`,
  )
}

export function repairChannelClusterLeader(
  channelType: number,
  channelId: string,
  input: RepairChannelClusterLeaderInput = {},
) {
  return jsonManagerFetch<ManagerChannelClusterRepairResponse>(
    `/manager/channel-cluster/${channelType}/${encodeURIComponent(channelId)}/repair`,
    { method: "POST", body: JSON.stringify(input) },
  )
}

export function transferChannelClusterLeader(
  channelType: number,
  channelId: string,
  input: TransferChannelClusterLeaderInput,
) {
  return jsonManagerFetch<ManagerChannelClusterLeaderTransferResponse>(
    `/manager/channel-cluster/${channelType}/${encodeURIComponent(channelId)}/leader/transfer`,
    { method: "POST", body: JSON.stringify(input) },
  )
}

export type DashboardMetricsSeriesDTO = {
  latest: number
  peak: number
  avg: number
  series: number[]
}

export type DashboardMetricsResponse = {
  generated_at: string
  window_seconds: number
  step_seconds: number
  points: number
  metrics: {
    send_per_sec: DashboardMetricsSeriesDTO
    deliver_per_sec: DashboardMetricsSeriesDTO
    connections: DashboardMetricsSeriesDTO
    send_latency_p99_ms: DashboardMetricsSeriesDTO
    delivery_latency_p99_ms: DashboardMetricsSeriesDTO
    send_fail_rate_percent: DashboardMetricsSeriesDTO
    delivery_fail_rate_percent: DashboardMetricsSeriesDTO
    active_channels: DashboardMetricsSeriesDTO
    retry_queue_depth: DashboardMetricsSeriesDTO
    fan_out_rate: DashboardMetricsSeriesDTO
  }
}

export function getDashboardMetrics(params?: { window?: string; step?: string }) {
  const search = new URLSearchParams()
  if (params?.window) search.set("window", params.window)
  if (params?.step) search.set("step", params.step)
  const query = search.toString()
  return jsonManagerFetch<DashboardMetricsResponse>(`/manager/dashboard/metrics${query ? `?${query}` : ""}`)
}

export function getBackupDashboard() {
  return jsonManagerFetch<ManagerBackupDashboard>("/manager/backups")
}

export function saveBackupPlan(input: ManagerBackupPlanInput) {
  return jsonManagerFetch<ManagerBackupConfigureResult>("/manager/backups/plan", {
    method: "PUT",
    body: JSON.stringify(input),
  })
}

export function testBackupRepository(expectedPlanRevision: number) {
  return jsonManagerFetch<ManagerBackupRepositoryTestResult>("/manager/backups/repository/test", {
    method: "POST",
    body: JSON.stringify({
      expected_plan_revision: expectedPlanRevision,
    }),
  })
}

export function startBackupJob() {
  return jsonManagerFetch<ManagerBackupJob>("/manager/backups/jobs", {
    method: "POST",
    body: JSON.stringify({}),
  })
}

export async function cancelBackupJob(jobID: string) {
  await managerFetch(`/manager/backups/jobs/${encodeURIComponent(jobID)}/cancel`, {
    method: "POST",
    body: JSON.stringify({}),
  })
}

export function getBackupArchive(archiveID: string) {
  return jsonManagerFetch<ManagerBackupArchiveDetail>(
    `/manager/backups/archives/${encodeURIComponent(archiveID)}`,
  )
}

export function verifyBackupArchive(archiveID: string) {
  return jsonManagerFetch<ManagerBackupArchiveDetail>(
    `/manager/backups/archives/${encodeURIComponent(archiveID)}/verify`,
    { method: "POST", body: JSON.stringify({}) },
  )
}

export function setBackupArchiveHold(archiveID: string, held: boolean, note = "") {
  return jsonManagerFetch<ManagerBackupArchive>(
    `/manager/backups/archives/${encodeURIComponent(archiveID)}/hold`,
    {
      method: "PUT",
      body: JSON.stringify({ held, note }),
    },
  )
}

export async function deleteBackupArchive(archiveID: string) {
  await managerFetch(`/manager/backups/archives/${encodeURIComponent(archiveID)}`, {
    method: "DELETE",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ confirmation: `DELETE ${archiveID}` }),
  })
}

export function startBackupRestore(archiveID: string, input: ManagerRestoreInput) {
  return jsonManagerFetch<ManagerRestoreJob>(
    `/manager/backups/archives/${encodeURIComponent(archiveID)}/restore`,
    {
      method: "POST",
      body: JSON.stringify(input),
    },
  )
}

export async function cancelBackupRestore(jobID: string) {
  await managerFetch(`/manager/backups/restores/${encodeURIComponent(jobID)}/cancel`, {
    method: "POST",
    body: JSON.stringify({}),
  })
}

export function getNodeConfigDocument(nodeId: number) {
  return jsonManagerFetch<ManagerNodeConfigDocument>(
    `/manager/nodes/${encodeURIComponent(String(nodeId))}/config/toml`,
  )
}
