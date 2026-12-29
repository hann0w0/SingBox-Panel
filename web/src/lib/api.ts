import axios from 'axios'
import type {
  HostTrafficCalcMode,
  HostTrafficSeries,
  Inbound,
  InboundSettings,
  InboundType,
  LatencyProbeType,
  LatencyTask,
  NotificationSettings,
  Outbound,
  OutboundSettings,
  OutboundType,
  Overview,
  RemoteConfig,
  RouteRule,
  RuleMatch,
  RuleSet,
  Server,
  ServerLatencyResponse,
  TrafficCalcMode,
  TrafficRange,
  TrafficSeries,
  User,
  UserTrafficRange,
  UserTrafficSeries,
} from './types'
import { sessionHeaders, useAuth } from './store'

const http = axios.create({ baseURL: '' })

// 从 Zustand 内存读取 Token，避免每次请求同步阻塞主线程的 localStorage I/O
http.interceptors.request.use((config) => {
  const token = useAuth.getState().token
  if (config.url === '/api/auth/login') config.headers.set('X-Panel-Session', 'login')
  else if (token) config.headers.set(sessionHeaders(token))
  return config
})

function requestAuthHeader(config: { headers?: unknown } | undefined): string | undefined {
  const headers = config?.headers as { get?: (k: string) => unknown; Authorization?: unknown; authorization?: unknown } | undefined
  if (!headers) return undefined
  const value = typeof headers.get === 'function' ? headers.get('X-Panel-Session') ?? headers.get('Authorization') : (headers.Authorization ?? headers.authorization)
  return typeof value === 'string' ? value : undefined
}

http.interceptors.response.use(
  (r) => r,
  async (err) => {
    if (axios.isAxiosError(err) && err.response?.data instanceof Blob) {
      try {
        const text = await err.response.data.text()
        try {
          err.response.data = JSON.parse(text)
        } catch {
          err.response.data = text
        }
      } catch {
        // leave original blob if unreadable
      }
    }
    const token = useAuth.getState().token
    // An in-flight request can still carry the previous token after a password
    // change. Its late 401 must not revoke the newly issued session.
    if (err?.response?.status === 401 && token &&
        requestAuthHeader(err.config) === (token.startsWith('cookie:') ? token : `Bearer ${token}`) &&
        !location.pathname.startsWith('/login')) {
      const from = `${location.pathname}${location.search}${location.hash}`
      useAuth.getState().logout()
      window.history.replaceState({ usr: { from } }, '', '/login')
      window.dispatchEvent(new PopStateEvent('popstate'))
    }
    return Promise.reject(err)
  },
)

// 从 axios 错误中提取人类可读的错误信息，使用类型安全的 isAxiosError 守卫
export function errMsg(e: unknown): string {
  if (axios.isAxiosError(e)) {
    const data = e.response?.data
    if (typeof data === 'string' && data.trim()) return data.trim()
    if (data && typeof data === 'object') {
      const obj = data as { error?: string; message?: string; msg?: string; output?: string }
      const picked = obj.error || obj.message || obj.msg || obj.output
      if (picked) return picked
    }
    return e.message || '请求失败'
  }
  return e instanceof Error ? e.message : '请求失败'
}

export function isCanceledRequest(e: unknown): boolean {
  return axios.isCancel(e) || (e instanceof DOMException && e.name === 'AbortError')
}

export interface ConfigApplyResult {
  apply_state: 'applied' | 'pending' | 'failed' | 'staged'
  apply_error?: string
  config_dirty?: boolean
}

// ---- auth ----
export const login = (username: string, password: string) =>
  http.post<{ token: string; user: User }>('/api/auth/login', { username, password }).then((r) => r.data)
export const logoutSession = () =>
  http.post<{ ok: boolean }>('/api/auth/logout', undefined, { timeout: 5000 }).then((r) => r.data)

// ---- current user ----
export const getMe = (signal?: AbortSignal) =>
  http
    .get<{ user: User; subscription_url: string }>('/api/user/me', { signal })
    .then((r) => r.data)

export interface UserNode {
  id?: string
  kind?: 'managed' | 'forward' | 'custom'
  server_id?: number
  inbound_id?: number
  inbound_tag?: string
  forwardable?: boolean
  forward_id?: number
  outbound_tag?: string
  bypass_server_routes?: boolean
  name: string
  type: string
  server: string
  port: number
  region?: string // ISO-ish code (US/HK/JP…) used to group nodes by continent
  link: string
  params: Record<string, string>
}
export const getUserNodes = (signal?: AbortSignal) =>
  http.get<{ nodes: UserNode[] }>('/api/user/nodes', { signal }).then((r) => r.data.nodes)
export const renameUserNode = (body: { id: string; name: string }) =>
  http.put<{ ok: boolean; id: string; name: string }>('/api/user/nodes/rename', body).then((r) => r.data)

export interface UserPrivateOutbound {
  id: number
  tag: string
  type: OutboundType
  server?: string
  port?: number
  remark: string
  link?: string
  params?: Record<string, string>
}
export const getUserOutbounds = (signal?: AbortSignal) =>
  http.get<{ outbounds: UserPrivateOutbound[] }>('/api/user/outbounds', { signal }).then((r) => r.data.outbounds)

export interface UserInboundOption {
  id: number
  server_id: number
  server_name: string
  tag: string
  type: string
  port: number
  multi_user: boolean
}
export const getUserInbounds = (signal?: AbortSignal) =>
  http.get<{ inbounds: UserInboundOption[] }>('/api/user/inbounds', { signal }).then((r) => r.data.inbounds)
export interface UserForward {
  id: number
  server_id: number
  server_name: string
  inbound_tag: string
  outbound_id: number
  outbound_tag: string
  bypass_server_routes?: boolean
  node_name: string
  remark: string
  enabled: boolean
}
export const getUserForwards = (signal?: AbortSignal) =>
  http.get<{ forwards: UserForward[] }>('/api/user/forwards', { signal }).then((r) => r.data.forwards)
export const createUserForward = (body: { inbound_server_id: number; inbound_tag: string; outbound_id: number; bypass_server_routes?: boolean; remark?: string }) =>
  http.post<{ forward: UserForward } & ConfigApplyResult>('/api/user/forwards', body).then((r) => r.data)
export const deleteUserForward = (id: number) =>
  http.delete<ConfigApplyResult>(`/api/user/forwards/${id}`).then((r) => r.data)
export const previewUserOutbound = (uri: string, signal?: AbortSignal) =>
  http.post<{ outbound: OutboundBody }>('/api/user/outbounds/preview', { uri }, { signal }).then((r) => r.data.outbound)
export const createUserOutbound = (body: OutboundBody) =>
  http.post<{ outbound: UserPrivateOutbound }>('/api/user/outbounds', body).then((r) => r.data.outbound)
export const importUserOutbound = (body: { uri?: string; url?: string; tag?: string }) =>
  http.post<{ outbounds: UserPrivateOutbound[] }>('/api/user/outbounds/import', body).then((r) => r.data)
export const deleteUserOutbound = (id: number) =>
  http.delete<{ ok: boolean }>(`/api/user/outbounds/${id}`).then((r) => r.data)
export const getMyTraffic = (range: UserTrafficRange = '24h', signal?: AbortSignal) =>
  http.get<UserTrafficSeries>('/api/user/traffic', { params: { range }, signal }).then((r) => r.data)

export interface ServerAuthUser {
  id: number
  name: string
  auth_user: string
}
export const listServerAuthUsers = (serverId: number, signal?: AbortSignal) =>
  http.get<{ users: ServerAuthUser[] }>(`/api/admin/servers/${serverId}/route-users`, { signal }).then((r) => r.data.users)

export interface SubscriptionSyncResult {
  apply_state: ConfigApplyResult['apply_state']
  pending_servers: number
  failed_servers: number
}
export const getSubscriptionSync = (signal?: AbortSignal) =>
  http.get<SubscriptionSyncResult>('/api/user/subscription-sync', { signal }).then((r) => r.data)
export const getAdminUserSubscriptionSync = (userId: number, signal?: AbortSignal) =>
  http.get<SubscriptionSyncResult>(`/api/admin/users/${userId}/subscription-sync`, { signal }).then((r) => r.data)
export interface AdminPrivateOutbound {
  id: number
}
export const getAdminUserOutbounds = (userId: number, signal?: AbortSignal) =>
  http.get<{ outbounds: AdminPrivateOutbound[] }>(`/api/admin/users/${userId}/outbounds`, { signal }).then((r) => r.data.outbounds)
export const deleteAdminUserOutbound = (userId: number, outboundId: number) =>
  http.delete<{ ok: boolean }>(`/api/admin/users/${userId}/outbounds/${outboundId}`).then((r) => r.data)
export const getAdminUserForwards = (userId: number, signal?: AbortSignal) =>
  http.get<{ forwards: UserForward[] }>(`/api/admin/users/${userId}/forwards`, { signal }).then((r) => r.data.forwards)
export const deleteAdminUserForward = (userId: number, forwardId: number) =>
  http.delete<ConfigApplyResult>(`/api/admin/users/${userId}/forwards/${forwardId}`).then((r) => r.data)

export const resetSub = () =>
  http.post<{ subscription_url: string; sync: SubscriptionSyncResult }>('/api/user/reset-sub').then((r) => r.data)

// ---- admin: overview ----
export const getOverview = (signal?: AbortSignal) =>
  http.get<Overview>('/api/admin/overview', { signal }).then((r) => r.data)

export const getSchemas = (signal?: AbortSignal) =>
  http.get<Record<string, unknown>>('/api/admin/schemas', { signal }).then((r) => r.data)

// ---- admin: servers ----
interface ServerBody {
  name: string
  address?: string
  region?: string
  remark?: string
  traffic_reset_day?: number
}
let serversMetaInFlight: Promise<{ servers: Server[]; latest_agent_version: string }> | null = null

export const getServersMeta = (signal?: AbortSignal) => {
  if (!signal && serversMetaInFlight) return serversMetaInFlight
  const req = http.get<{ servers: Server[]; latest_agent_version: string }>('/api/admin/servers', { signal }).then((r) => r.data)
  if (!signal) {
    serversMetaInFlight = req.finally(() => { serversMetaInFlight = null })
    return serversMetaInFlight
  }
  return req
}
export const listServers = (signal?: AbortSignal) =>
  getServersMeta(signal).then((r) => r.servers)
export const createServer = (body: ServerBody) =>
  http.post<{ server: Server; install_command: string; public_url: string }>('/api/admin/servers', body).then((r) => r.data)
export const getServer = (id: number, signal?: AbortSignal) =>
  http.get<{ server: Server; install_command: string; public_url: string }>(`/api/admin/servers/${id}`, { signal }).then((r) => r.data)
export const updateServer = (id: number, body: ServerBody) =>
  http.put(`/api/admin/servers/${id}`, body).then((r) => r.data)
export const rotateAgentToken = (id: number) =>
  http.post<{ ok: boolean; install_command: string }>(`/api/admin/servers/${id}/rotate-agent-token`).then((r) => r.data)
export const updateServerOrder = (ids: number[]) =>
  http.put('/api/admin/servers/order', { ids }).then((r) => r.data)
export const deleteServer = (id: number) => http.delete(`/api/admin/servers/${id}`).then((r) => r.data)
export interface SingboxReleases {
  stable: string
  beta: string
  stable_versions?: string[]
  beta_versions?: string[]
}
export const getSingboxReleases = (signal?: AbortSignal) =>
  http.get<SingboxReleases>('/api/admin/singbox/releases', { signal }).then((r) => r.data)
export const installSingbox = (id: number, body: { channel?: string; version?: string; method?: string }, signal?: AbortSignal) =>
  http.post<{ ok: boolean; output: string }>(`/api/admin/servers/${id}/install-singbox`, body, { signal }).then((r) => r.data)
export interface SingboxInstallServerResult {
  server_id: number
  server_name: string
  status: 'pending' | 'running' | 'succeeded' | 'failed'
  success: boolean
  singbox_version?: string
  output?: string
  error?: string
}
export interface SingboxInstallJob {
  id: string
  channel: string
  version?: string
  method: string
  status: 'running' | 'completed'
  requested: number
  completed: number
  succeeded: number
  failed: number
  results: SingboxInstallServerResult[]
  created_at: string
  updated_at: string
  finished_at?: string
}
export const startSingboxInstallJob = (
  body: { server_ids?: number[]; channel?: string; version?: string; method?: string },
  signal?: AbortSignal,
) => http.post<SingboxInstallJob>('/api/admin/servers/install-singbox-jobs', body, { signal }).then((r) => r.data)
export const getSingboxInstallJob = (jobID: string, signal?: AbortSignal) =>
  http.get<SingboxInstallJob>(`/api/admin/servers/install-singbox-jobs/${encodeURIComponent(jobID)}`, { signal }).then((r) => r.data)

const sleepWithAbort = (ms: number, signal?: AbortSignal) =>
  new Promise<void>((resolve, reject) => {
    if (signal?.aborted) {
      reject(new DOMException('Aborted', 'AbortError'))
      return
    }
    const timer = window.setTimeout(() => {
      signal?.removeEventListener('abort', onAbort)
      resolve()
    }, ms)
    const onAbort = () => {
      window.clearTimeout(timer)
      reject(new DOMException('Aborted', 'AbortError'))
    }
    signal?.addEventListener('abort', onAbort, { once: true })
  })

export async function waitForSingboxInstallJob(
  initial: SingboxInstallJob,
  options: {
    signal?: AbortSignal
    pollIntervalMs?: number
    maxConsecutiveErrors?: number
    onProgress?: (job: SingboxInstallJob) => void
  } = {},
): Promise<SingboxInstallJob> {
  let job = initial
  options.onProgress?.(job)
  const pollIntervalMs = options.pollIntervalMs ?? 2000
  const maxConsecutiveErrors = options.maxConsecutiveErrors ?? 15
  let consecutiveErrors = 0
  while (job.status !== 'completed') {
    await sleepWithAbort(pollIntervalMs, options.signal)
    try {
      job = await getSingboxInstallJob(job.id, options.signal)
      consecutiveErrors = 0
      options.onProgress?.(job)
    } catch (err) {
      if (isCanceledRequest(err)) throw err
      const status = axios.isAxiosError(err) ? err.response?.status : undefined
      if (status === 401 || status === 403 || status === 404) throw err
      consecutiveErrors += 1
      if (consecutiveErrors >= maxConsecutiveErrors) throw err
    }
  }
  return job
}
export const uninstallSingbox = (id: number) =>
  http.post<{ ok: boolean; output: string }>(`/api/admin/servers/${id}/uninstall-singbox`).then((r) => r.data)
export const uninstallAgent = (id: number) =>
  http.post<{ ok: boolean; output: string }>(`/api/admin/servers/${id}/uninstall-agent`).then((r) => r.data)
export const serviceAction = (id: number, action: string) =>
  http.post<{ ok: boolean; output: string }>(`/api/admin/servers/${id}/service`, { action }).then((r) => r.data)
export const updateAgent = (id: number) =>
  http.post<{ ok: boolean; updated: boolean; output: string }>(`/api/admin/servers/${id}/update-agent`).then((r) => r.data)
export interface AgentUpdateResult {
  server_id: number
  server_name: string
  success: boolean
  output?: string
  error?: string
}
export interface AgentUpdateBatchResult {
  ok: boolean
  message: string
  count: number
  requested: number
  succeeded: number
  failed: number
  results: AgentUpdateResult[]
}
export interface AgentUpdateJobServerResult {
  server_id: number
  server_name: string
  status: 'pending' | 'running' | 'succeeded' | 'failed'
  success: boolean
  output?: string
  error?: string
}
export interface AgentUpdateJob {
  id: string
  status: 'running' | 'completed'
  requested: number
  completed: number
  succeeded: number
  failed: number
  results: AgentUpdateJobServerResult[]
  created_at: string
  updated_at: string
  finished_at?: string
}
export const updateAllAgents = () =>
  http.post<AgentUpdateBatchResult>('/api/admin/servers/update-all-agents').then((r) => r.data)
export const startAgentUpdateJob = (body?: { server_ids?: number[] }, signal?: AbortSignal) =>
  http.post<AgentUpdateJob>('/api/admin/servers/update-agent-jobs', body ?? {}, { signal }).then((r) => r.data)
export const getAgentUpdateJob = (jobID: string, signal?: AbortSignal) =>
  http.get<AgentUpdateJob>(`/api/admin/servers/update-agent-jobs/${encodeURIComponent(jobID)}`, { signal }).then((r) => r.data)

export async function waitForAgentUpdateJob(
  initial: AgentUpdateJob,
  options: {
    signal?: AbortSignal
    pollIntervalMs?: number
    maxConsecutiveErrors?: number
    onProgress?: (job: AgentUpdateJob) => void
  } = {},
): Promise<AgentUpdateJob> {
  let job = initial
  options.onProgress?.(job)
  const pollIntervalMs = options.pollIntervalMs ?? 2000
  const maxConsecutiveErrors = options.maxConsecutiveErrors ?? 15
  let consecutiveErrors = 0
  while (job.status !== 'completed') {
    await sleepWithAbort(pollIntervalMs, options.signal)
    try {
      job = await getAgentUpdateJob(job.id, options.signal)
      consecutiveErrors = 0
      options.onProgress?.(job)
    } catch (err) {
      if (isCanceledRequest(err)) throw err
      const status = axios.isAxiosError(err) ? err.response?.status : undefined
      if (status === 401 || status === 403 || status === 404) throw err
      consecutiveErrors += 1
      if (consecutiveErrors >= maxConsecutiveErrors) throw err
    }
  }
  return job
}
export const setConfigMode = (id: number, mode: 'managed') =>
  http.post<{ ok: boolean; config_mode: string }>(`/api/admin/servers/${id}/config-mode`, { mode }).then((r) => r.data)
export const serverLogs = (id: number, lines = 200, signal?: AbortSignal) =>
  http.get<{ text: string }>(`/api/admin/servers/${id}/logs`, { params: { lines }, signal }).then((r) => r.data.text)
export const getServerTraffic = (id: number, range: TrafficRange = '24h', signal?: AbortSignal) =>
  http.get<TrafficSeries>(`/api/admin/servers/${id}/traffic`, { params: { range }, signal }).then((r) => r.data)
export const getServerHostTraffic = (id: number, range: TrafficRange = '24h', signal?: AbortSignal) =>
  http.get<HostTrafficSeries>(`/api/admin/servers/${id}/host-traffic`, { params: { range }, signal }).then((r) => r.data)
export interface HostTrafficConfigBody {
  limit?: number
  reset_day?: number
  reset_hour?: number
  timezone?: string
  calc_mode?: HostTrafficCalcMode
  adjust_upload?: number
  adjust_download?: number
}
export const updateServerHostTrafficConfig = (id: number, body: HostTrafficConfigBody, range: TrafficRange = '24h') =>
  http.put<HostTrafficSeries>(`/api/admin/servers/${id}/host-traffic/config`, body, { params: { range } }).then((r) => r.data)
export interface MonitorSettings {
  host_monitor_enabled: boolean
}
export const getMonitorSettings = (signal?: AbortSignal) =>
  http.get<MonitorSettings>('/api/admin/monitor/settings', { signal }).then((r) => r.data)
export const updateMonitorSettings = (host_monitor_enabled: boolean) =>
  http.put<MonitorSettings>('/api/admin/monitor/settings', { host_monitor_enabled }).then((r) => r.data)
export interface NotificationSettingsBody {
  enabled?: boolean
  telegram_enabled?: boolean
  telegram_bot_token?: string
  clear_telegram_bot_token?: boolean
  telegram_chat_id?: string
  telegram_api_base?: string
  webhook_enabled?: boolean
  webhook_url?: string
  webhook_secret?: string
  clear_webhook_secret?: boolean
  server_offline_enabled?: boolean
  offline_grace_minutes?: number
  latency_down_enabled?: boolean
  latency_grace_minutes?: number
  traffic_alert_enabled?: boolean
  traffic_threshold_percent?: number
  notify_recovery?: boolean
  message_template?: string
}
export const getNotificationSettings = (signal?: AbortSignal) =>
  http.get<NotificationSettings>('/api/admin/notifications/settings', { signal }).then((r) => r.data)
export const updateNotificationSettings = (body: NotificationSettingsBody) =>
  http.put<NotificationSettings>('/api/admin/notifications/settings', body).then((r) => r.data)
export const testNotification = (body?: NotificationSettingsBody) =>
  http.post<{ ok: boolean }>('/api/admin/notifications/test', body ?? {}).then((r) => r.data)
export const getServerLatency = (id: number, range: TrafficRange = '24h', signal?: AbortSignal) =>
  http.get<ServerLatencyResponse>(`/api/admin/servers/${id}/latency`, { params: { range }, signal }).then((r) => r.data)
export const listLatencyTasks = (signal?: AbortSignal) =>
  http.get<{ tasks: LatencyTask[] }>('/api/admin/latency-tasks', { signal }).then((r) => r.data.tasks || [])
export interface LatencyTaskBody {
  name: string
  type: LatencyProbeType
  target: string
  interval_sec: number
  all_servers: boolean
  server_ids?: number[]
  enabled?: boolean
}
export const createLatencyTask = (body: LatencyTaskBody) =>
  http.post<{ task: LatencyTask }>('/api/admin/latency-tasks', body).then((r) => r.data.task)
export const updateLatencyTask = (id: number, body: LatencyTaskBody) =>
  http.put<{ task: LatencyTask }>(`/api/admin/latency-tasks/${id}`, body).then((r) => r.data.task)
export const deleteLatencyTask = (id: number) =>
  http.delete<{ ok: boolean }>(`/api/admin/latency-tasks/${id}`).then((r) => r.data)
export const remoteConfig = (id: number, signal?: AbortSignal) =>
  http.get<RemoteConfig>(`/api/admin/servers/${id}/remote-config`, { signal }).then((r) => r.data)
export const applyRawConfig = (id: number, config: string) =>
  http.post<{ ok: boolean; output: string; summary: ImportSummary; config_mode: 'managed' | 'raw'; warnings?: string[] }>(`/api/admin/servers/${id}/apply-raw`, { config }).then((r) => r.data)
export const resetConfigOverlay = (id: number) =>
  http.post<Partial<ConfigApplyResult> & { ok: boolean; has_config_overlay?: boolean }>(`/api/admin/servers/${id}/config-overlay/reset`).then((r) => r.data)

// ---- admin: inbounds ----
interface InboundBody {
  type: InboundType
  tag?: string
  listen_port: number
  settings?: InboundSettings
  remark?: string
  enabled?: boolean
}
export const createInbound = (serverId: number, body: InboundBody) =>
  http.post<{ inbound: Inbound } & ConfigApplyResult>(`/api/admin/servers/${serverId}/inbounds`, body).then((r) => r.data)
export const updateInbound = (serverId: number, inboundId: number, body: Partial<InboundBody>) =>
  http.put<{ inbound: Inbound } & Partial<ConfigApplyResult>>(`/api/admin/servers/${serverId}/inbounds/${inboundId}`, body).then((r) => r.data)
export const deleteInbound = (serverId: number, inboundId: number) =>
  http.delete<ConfigApplyResult>(`/api/admin/servers/${serverId}/inbounds/${inboundId}`).then((r) => r.data)
export const reorderInbounds = (serverId: number, order: number[]) =>
  http.put<{ ok: boolean }>(`/api/admin/servers/${serverId}/inbounds/reorder`, { order }).then((r) => r.data)

// ---- admin: outbounds (landing / transit targets) ----
export type OutboundSourceKind = 'inbound' | 'custom_node'
export interface OutboundSource {
  kind: OutboundSourceKind
  id: number
  name: string
  group?: string
  type?: string
  server?: string
  server_port?: number
  disabled?: boolean
  unavailable_reason?: string
}
export interface OutboundBody {
  tag: string
  type: OutboundType
  settings?: OutboundSettings
  remark?: string
  sort?: number
  source_kind?: OutboundSourceKind
  source_id?: number
}
export type OutboundPreviewRequest =
  | { uri: string }
  | { source_kind: OutboundSourceKind; source_id: number }
export const listOutboundSources = (serverId: number, signal?: AbortSignal) =>
  http.get<{ sources: OutboundSource[] }>(`/api/admin/servers/${serverId}/outbound-sources`, { signal }).then((r) => r.data.sources)
export const previewOutboundImport = (serverId: number, body: OutboundPreviewRequest, signal?: AbortSignal) =>
  http.post<{ outbound: OutboundBody }>(`/api/admin/servers/${serverId}/outbound-preview`, body, { signal }).then((r) => r.data.outbound)
export const listOutbounds = (serverId: number, signal?: AbortSignal) =>
  http.get<{ outbounds: Outbound[] }>(`/api/admin/servers/${serverId}/outbounds`, { signal }).then((r) => r.data.outbounds)
export const createOutbound = (serverId: number, body: OutboundBody) =>
  http.post<{ outbound: Outbound } & ConfigApplyResult>(`/api/admin/servers/${serverId}/outbounds`, body).then((r) => r.data)
export const updateOutbound = (serverId: number, id: number, body: OutboundBody) =>
  http.put<{ outbound: Outbound } & ConfigApplyResult>(`/api/admin/servers/${serverId}/outbounds/${id}`, body).then((r) => r.data)
export const deleteOutbound = (serverId: number, id: number) =>
  http.delete<ConfigApplyResult>(`/api/admin/servers/${serverId}/outbounds/${id}`).then((r) => r.data)
export const reorderOutbounds = (serverId: number, order: number[]) =>
  http.put<{ ok: boolean }>(`/api/admin/servers/${serverId}/outbounds/reorder`, { order }).then((r) => r.data)
export interface OutboundTest {
  ok: boolean
  latency_ms: number
  error?: string
  inconclusive?: boolean
  note?: string
  target: string
}
// Reachability of a landing target, measured FROM the node itself.
export const testOutbound = (serverId: number, id: number, signal?: AbortSignal) =>
  http.post<OutboundTest>(`/api/admin/servers/${serverId}/outbounds/${id}/test`, undefined, { signal }).then((r) => r.data)

// ---- admin: route rules (分流) ----
interface RuleBody {
  match?: RuleMatch
  outbound: string
  remark?: string
  sort?: number
  enabled?: boolean
}
export const listRules = (serverId: number, signal?: AbortSignal) =>
  http.get<{ rules: RouteRule[] }>(`/api/admin/servers/${serverId}/rules`, { signal }).then((r) => r.data.rules)
export const createRule = (serverId: number, body: RuleBody) =>
  http.post<{ rule: RouteRule } & ConfigApplyResult>(`/api/admin/servers/${serverId}/rules`, body).then((r) => r.data)
export const updateRule = (serverId: number, id: number, body: RuleBody) =>
  http.put<{ rule: RouteRule } & ConfigApplyResult>(`/api/admin/servers/${serverId}/rules/${id}`, body).then((r) => r.data)
export const deleteRule = (serverId: number, id: number) =>
  http.delete<ConfigApplyResult>(`/api/admin/servers/${serverId}/rules/${id}`).then((r) => r.data)
export const reorderRules = (serverId: number, order: number[]) =>
  http.put<ConfigApplyResult>(`/api/admin/servers/${serverId}/rules/reorder`, { order }).then((r) => r.data)

// ---- admin: shared rule sets (规则集) ----
export interface RuleSetBody {
  tag: string
  type: 'remote' | 'local'
  format: 'binary' | 'source'
  url?: string
  path?: string
  update_interval?: string
}
export const listSharedRuleSets = (signal?: AbortSignal) =>
  http.get<{ rulesets: RuleSet[] }>('/api/admin/rulesets', { signal }).then((r) => r.data.rulesets)
export const createSharedRuleSet = (body: RuleSetBody) =>
  http.post<{ ruleset: RuleSet }>('/api/admin/rulesets', body).then((r) => r.data)
export const updateSharedRuleSet = (id: number, body: RuleSetBody) =>
  http.put<{ ruleset: RuleSet }>(`/api/admin/rulesets/${id}`, body).then((r) => r.data)
export const deleteSharedRuleSet = (id: number) =>
  http.delete<{ ok: boolean }>(`/api/admin/rulesets/${id}`).then((r) => r.data)
// ---- admin: import an existing config into the panel ----
export interface ImportSummary {
  inbounds: { tag: string; type: string; listen_port: number; single_user: boolean; users: number }[] | null
  outbounds: { tag: string; type: string; info: string }[] | null
  rules: { inbound: string[] | null; outbound: string; info: string }[] | null
  rulesets: { tag: string; type: string; info: string }[] | null
  final: string
  skipped: string[] | null
}
export const importConfig = (serverId: number, opts: { config?: string; dry_run?: boolean }, signal?: AbortSignal) =>
  http
    .post<{ summary: ImportSummary; dry_run?: boolean }>(`/api/admin/servers/${serverId}/import-config`, opts, { signal })
    .then((r) => r.data)

export const setFinalOutbound = (serverId: number, outbound: string) =>
  http.put<ConfigApplyResult>(`/api/admin/servers/${serverId}/final-outbound`, { outbound }).then((r) => r.data)

export const setServerLogLevel = (serverId: number, level: string) =>
  http.put<ConfigApplyResult & { ok: boolean; log_level: string }>(`/api/admin/servers/${serverId}/log-level`, { level }).then((r) => r.data)

export const applyServerConfig = (serverId: number) =>
  http.post<ConfigApplyResult & { ok: boolean }>(`/api/admin/servers/${serverId}/apply-config`).then((r) => r.data)

// ---- admin: log streaming (实时日志推流) ----
export const streamLogs = (serverId: number, body: { enable: boolean; lines?: number; session_id: string }) =>
  http.post<{ ok: boolean; output: string }>(`/api/admin/servers/${serverId}/stream-logs`, body).then((r) => r.data)

// ---- admin: node formats（节点格式：URI / Clash / Surge）----
export interface NodeFormatItem {
  tag: string
  type: string
  name: string
  server: string
  port: number
  params: Record<string, string>
  uri: string
  clash: string
  surge: string
}

export interface NodeFormats {
  users: { id: number; email: string }[]
  multi_user_count: number
  user_id: number
  items: NodeFormatItem[]
  uri: string
  clash: string
  surge: string
}
export const getNodeFormats = (serverId: number, signal?: AbortSignal, userId?: number) =>
  http.get<NodeFormats>(`/api/admin/servers/${serverId}/node-formats`, { signal, params: userId ? { user_id: userId } : undefined }).then((r) => r.data)

// ---- admin: users ----
interface UserBody {
  email?: string
  password?: string
  server_ids?: number[]
  inbound_ids?: number[]
  expire_at?: number | null
  enabled?: boolean
  forwarding_enabled?: boolean
  traffic_limit?: number
  traffic_reset_day?: number
  traffic_calc_mode?: TrafficCalcMode
}
export const listUsers = (signal?: AbortSignal) =>
  http.get<{ users: User[] }>('/api/admin/users', { signal }).then((r) => r.data.users)
export const getUser = (id: number, signal?: AbortSignal) =>
  http.get<{ user: User; subscription_url: string }>(`/api/admin/users/${id}`, { signal }).then((r) => r.data)
export const createUser = (body: UserBody) =>
  http.post<{ user: User }>('/api/admin/users', body).then((r) => r.data.user)
export const updateUser = (id: number, body: UserBody) =>
  http.put<{ user: User; token?: string }>(`/api/admin/users/${id}`, body).then((r) => {
    const auth = useAuth.getState()
    if (r.data.token && auth.user?.id === r.data.user.id) {
      auth.setAuth(r.data.token, r.data.user)
    }
    return r.data.user
  })
export const changeMyPassword = (old_password: string, new_password: string) =>
  http.post<{ ok: boolean; token?: string }>('/api/user/change-password', { old_password, new_password }).then((r) => {
    const auth = useAuth.getState()
    if (r.data.token && auth.user) {
      auth.setAuth(r.data.token, auth.user)
    }
    return r.data
  })
export const deleteUser = (id: number) => http.delete(`/api/admin/users/${id}`).then((r) => r.data)
export const resetUserTraffic = (id: number) =>
  http.post<{ user: User }>(`/api/admin/users/${id}/reset-traffic`).then((r) => r.data.user)

export interface SubscriptionFetch {
  id: number
  user_id: number
  ip: string
  client: string
  format: string
  user_agent: string
  status: number
  created_at: string
}
export interface SubscriptionIPSummary {
  ip: string
  client: string
  format: string
  fetches: number
  failures: number
  client_count: number
  last_seen: string
}
export interface SubscriptionHistorySummary {
  ips: SubscriptionIPSummary[]
  total: number
  until: string
}
export interface SubscriptionIPLocation {
  ip: string
  status: 'ok' | 'unknown' | 'private' | 'error'
  country?: string
  country_code?: string
  region?: string
  city?: string
  organization?: string
  asn?: number
}
export const getUserSubFetches = (id: number, range: UserTrafficRange = '30d', signal?: AbortSignal) =>
  http.get<SubscriptionHistorySummary>(`/api/admin/users/${id}/sub-fetches`, { params: { range }, signal }).then((r) => r.data)
export const getUserSubFetchDetails = (id: number, params: { ip: string; range: UserTrafficRange; until: string; before?: string; limit?: number }, signal?: AbortSignal) =>
  http.get<{ fetches: SubscriptionFetch[]; next_cursor: string; until: string }>(`/api/admin/users/${id}/sub-fetches`, { params, signal }).then((r) => r.data)
export const getUserSubFetchLocation = (id: number, ip: string, signal?: AbortSignal) =>
  http.get<SubscriptionIPLocation>(`/api/admin/users/${id}/sub-fetch-location`, { params: { ip }, signal }).then((r) => r.data)
export const getUserTraffic = (id: number, range: UserTrafficRange = '24h', signal?: AbortSignal) =>
  http.get<UserTrafficSeries>(`/api/admin/users/${id}/traffic`, { params: { range }, signal }).then((r) => r.data)

export interface UserAccess {
  user_id: number
  server_ids: number[]
  server_wide: boolean
  inbound_ids: number[]
  custom_node_ids: number[]
  node_order: UserNodeOrderItem[]
}
export interface UserNodeOrderItem {
  node_type: 'managed' | 'custom'
  node_id: number
  custom_name?: string
}
export const getUserAccess = (id: number, signal?: AbortSignal) =>
  http.get<{ access: UserAccess }>(`/api/admin/users/${id}/access`, { signal }).then((r) => r.data.access)
export const updateUserAccess = (id: number, body: Pick<UserAccess, 'server_ids' | 'inbound_ids' | 'custom_node_ids' | 'node_order'>) =>
  http.put<{ access: UserAccess }>(`/api/admin/users/${id}/access`, body).then((r) => r.data.access)

// ---- admin: custom (external) subscription nodes ----
export interface CustomNode {
  id: number
  all_users: boolean
  user_ids: number[]
  excluded_user_ids: number[]
  user_emails?: string[]
  name: string
  group: string
  link: string
  protocol: string
  address: string
  port: number
  params: Record<string, unknown> | null
  sort_order: number
  subscription_id?: number | null
  detail?: {
    protocol: string
    address: string
    port: number
    region?: string
    uri?: string
    params: Record<string, string>
  }
}
export interface CustomNodeBody {
  name?: string
  group?: string
  link?: string
  protocol?: string
  address?: string
  port?: number
  params?: Record<string, unknown> | null
  all_users?: boolean
  user_ids?: number[]
  excluded_user_ids?: number[]
  sort_order?: number
}
export const listCustomNodes = (signal?: AbortSignal) =>
  http.get<{ nodes: CustomNode[] }>('/api/admin/custom-nodes', { signal }).then((r) => r.data.nodes)
export const createCustomNode = (body: CustomNodeBody) =>
  http.post<{ node: CustomNode }>('/api/admin/custom-nodes', body).then((r) => r.data.node)
export const updateCustomNode = (id: number, body: CustomNodeBody) =>
  http.put<{ node: CustomNode }>(`/api/admin/custom-nodes/${id}`, body).then((r) => r.data.node)
export const deleteCustomNode = (id: number) => http.delete(`/api/admin/custom-nodes/${id}`).then((r) => r.data)
export const batchSetCustomNodeGroup = (ids: number[], group: string) =>
  http.post('/api/admin/custom-nodes/batch-group', { ids, group }).then((r) => r.data)

export interface CustomNodeSubscription {
  id: number
  name: string
  url: string
  group: string
  auto_update: boolean
  update_interval_minutes: number
  base_sort_order: number
  name_rewrite_rules: NameRewriteRule[]
  last_sync_at?: string | null
  last_success_at?: string | null
  last_sync_status?: '' | 'success' | 'partial' | 'failed'
  last_error: string
  source_type: string
  node_count: number
  created_at: string
  updated_at: string
}

export interface NameRewriteRule {
  action?: 'rename' | 'replace_text' | 'exclude_protocol' | 'include_node' | 'exclude_node'
  pattern: string
  replacement: string
  match_mode?: 'text' | 'regexp'
}

export interface CustomNodeSubscriptionBody {
  name: string
  url: string
  group?: string
  auto_update?: boolean
  update_interval_minutes?: number
  base_sort_order?: number
  name_rewrite_rules?: NameRewriteRule[]
}

export interface CustomNodeSubscriptionSync {
  created: number
  updated: number
  deleted: number
  total: number
  skipped: number
  filtered: number
}

export const listCustomNodeSubscriptions = (signal?: AbortSignal) =>
  http.get<{ subscriptions: CustomNodeSubscription[] }>('/api/admin/custom-node-subscriptions', { signal }).then((r) => r.data.subscriptions)
export const createCustomNodeSubscription = (body: CustomNodeSubscriptionBody) =>
  http
    .post<{ subscription: CustomNodeSubscription; sync: CustomNodeSubscriptionSync; sync_error?: string }>('/api/admin/custom-node-subscriptions', body)
    .then((r) => r.data)
export const updateCustomNodeSubscription = (id: number, body: CustomNodeSubscriptionBody) =>
  http.put<{ subscription: CustomNodeSubscription }>(`/api/admin/custom-node-subscriptions/${id}`, body).then((r) => r.data.subscription)
export const deleteCustomNodeSubscription = (id: number) =>
  http.delete(`/api/admin/custom-node-subscriptions/${id}`).then((r) => r.data)
export const syncCustomNodeSubscription = (id: number) =>
  http
    .post<{ subscription: CustomNodeSubscription; sync: CustomNodeSubscriptionSync }>(`/api/admin/custom-node-subscriptions/${id}/sync`)
    .then((r) => r.data)

// ---- admin: panel maintenance（面板设置：版本更新 + 数据备份）----
export interface MaintenanceInfo {
  deployment?: 'binary' | 'docker'
  current_version: string
  update_supported: boolean
  reinstall_supported?: boolean
  instance_id?: string
  update_operation?: { id: string; status: 'running' | 'succeeded' | 'rolled_back' | 'failed' }
  update_reason?: string
  latest_version?: string
  has_update?: boolean
  source_has_update?: boolean
  latest_error?: string
  db_driver: string
  uptime_seconds: number
}
export const getMaintenanceInfo = (signal?: AbortSignal, refresh = false) =>
  http.get<MaintenanceInfo>('/api/admin/maintenance/info', {
    signal,
    params: refresh ? { refresh: 1 } : undefined,
  }).then((r) => r.data)
export type PanelRelease = { version: string; name?: string; published_at?: string; prerelease: boolean; current: boolean }
export const listPanelReleases = (signal?: AbortSignal, refresh = false) =>
  http.get<{ releases: PanelRelease[] }>('/api/admin/maintenance/releases', {
    signal,
    params: refresh ? { refresh: 1 } : undefined,
  }).then((r) => r.data.releases)
export const selfUpdate = (version?: string, force = false) =>
  http
    .post<{ ok: boolean; updated: boolean; message: string; version?: string; operation_id?: string }>(
      '/api/admin/maintenance/update',
      { ...(version ? { version } : {}), force },
    )
    .then((r) => r.data)

// downloadBackup fetches the .tar.gz as a blob and triggers a browser download,
// preserving the server-provided filename.
export const downloadBackup = async (): Promise<void> => {
  const resp = await http.get('/api/admin/maintenance/backup', { responseType: 'blob' })
  const dispo = (resp.headers['content-disposition'] as string) || ''
  const m = dispo.match(/filename="?([^"]+)"?/)
  const filename = m ? m[1] : 'singbox-panel-backup.tar.gz'
  const url = URL.createObjectURL(resp.data as Blob)
  const a = document.createElement('a')
  a.href = url
  a.download = filename
  document.body.appendChild(a)
  a.click()
  document.body.removeChild(a)
  // Safari may not start consuming the blob until after the click handler has
  // returned. Revoking synchronously can therefore cancel an otherwise valid
  // download on iOS and macOS.
  window.setTimeout(() => URL.revokeObjectURL(url), 1000)
}

// restoreBackup uploads a backup archive; on success the panel restarts to load
// the imported database.
export interface RestoreBackupResult {
  ok: boolean
  restarting: boolean
  secret_applied: boolean
  message: string
}

export const restoreBackup = (file: File) => {
  const fd = new FormData()
  fd.append('file', file)
  return http
    .post<RestoreBackupResult>(
      '/api/admin/maintenance/restore',
      fd,
    )
    .then((r) => r.data)
}

export interface OneDriveBackupFile {
  id: string
  name: string
  size: number
  lastModifiedDateTime: string
}

export interface OneDriveStatus {
  connected: boolean
  auto_sync: boolean
  interval_hours: number
  last_sync_at?: string
  last_backup_name?: string
  last_error?: string
  cloud_error?: string
  folder: string
  backup_name: string
  files: OneDriveBackupFile[]
}

export const getOneDriveStatus = (signal?: AbortSignal) =>
  http.get<OneDriveStatus>('/api/admin/maintenance/onedrive', { signal }).then((r) => r.data)

export interface OneDriveAuthStart {
  session_id: string
  user_code: string
  verification_uri: string
  verification_uri_complete?: string
  message?: string
  interval: number
  expires_in: number
}

export const startOneDriveAuth = (signal?: AbortSignal) =>
  http.post<OneDriveAuthStart>('/api/admin/maintenance/onedrive/auth/start', undefined, { signal }).then((r) => r.data)

export const pollOneDriveAuth = (sessionID: string, signal?: AbortSignal) =>
  http
    .post<{ status: 'pending' | 'connected'; interval?: number }>(
      `/api/admin/maintenance/onedrive/auth/${encodeURIComponent(sessionID)}/poll`,
      undefined,
      { signal },
    )
    .then((r) => r.data)

export const syncOneDriveBackup = () =>
  http
    .post<{ ok: boolean; name: string; message: string }>('/api/admin/maintenance/onedrive/sync')
    .then((r) => r.data)

export const downloadOneDriveBackup = async (id: string, name: string): Promise<void> => {
  const resp = await http.get(`/api/admin/maintenance/onedrive/backups/${encodeURIComponent(id)}/download`, {
    responseType: 'blob',
  })
  const url = URL.createObjectURL(resp.data as Blob)
  const a = document.createElement('a')
  a.href = url
  a.download = name
  document.body.appendChild(a)
  a.click()
  document.body.removeChild(a)
  window.setTimeout(() => URL.revokeObjectURL(url), 1000)
}

export const restoreOneDriveBackup = (id: string) =>
  http
    .post<RestoreBackupResult>(
      `/api/admin/maintenance/onedrive/backups/${encodeURIComponent(id)}/restore`,
      {},
    )
    .then((r) => r.data)

export const deleteOneDriveBackup = (id: string) =>
  http.delete<{ ok: boolean }>(`/api/admin/maintenance/onedrive/backups/${encodeURIComponent(id)}`).then((r) => r.data)

export interface PanelEvent {
  id: number
  level: 'info' | 'warn' | 'error'
  category: string
  action: string
  target: string
  server_id?: number
  user_id?: number
  actor: string
  message: string
  error?: string
  created_at: string
}

export const listPanelEvents = (
  params: { level?: string; category?: string; q?: string; offset?: number; limit?: number } = {},
  signal?: AbortSignal,
) =>
  http.get<{ events: PanelEvent[]; has_more: boolean }>('/api/admin/events', { params, signal }).then((r) => r.data)

export const clearPanelEvents = () =>
  http.delete<{ ok: boolean }>('/api/admin/events').then((r) => r.data)

export interface DDNSCredentialsInput {
  api_token?: string
  secret_id?: string
  secret_key?: string
  access_key_id?: string
  access_key_secret?: string
  access_key?: string
  secret?: string
  region?: string
  endpoint?: string
}

export interface DDNSProviderBody {
  name: string
  type: import('./types').DDNSProviderType
  default_zone?: string
  is_default?: boolean
  credentials: DDNSCredentialsInput
}

export interface DDNSRecordBody {
  server_id: number
  provider_id: number
  zone?: string
  domain: string
  record_mode: import('./types').DDNSRecordMode
  ttl?: number
  proxied?: boolean
  sync_server_address?: boolean
  enabled?: boolean
}

export interface DDNSBatchBindBody {
  provider_id: number
  zone?: string
  record_mode: import('./types').DDNSRecordMode
  ttl?: number
  proxied?: boolean
  sync_server_address?: boolean
  items: { server_id: number; domain: string }[]
}

export const listDDNSProviders = (signal?: AbortSignal) =>
  http.get<{ providers: import('./types').DDNSProvider[] }>('/api/admin/ddns/providers', { signal }).then((r) => r.data.providers || [])

export const createDDNSProvider = (body: DDNSProviderBody) =>
  http.post<{ provider: import('./types').DDNSProvider }>('/api/admin/ddns/providers', body).then((r) => r.data.provider)

export const updateDDNSProvider = (id: number, body: DDNSProviderBody) =>
  http.put<{ provider: import('./types').DDNSProvider }>(`/api/admin/ddns/providers/${id}`, body).then((r) => r.data.provider)

export const deleteDDNSProvider = (id: number) =>
  http.delete<{ ok: boolean }>(`/api/admin/ddns/providers/${id}`).then((r) => r.data)

export const testDDNSProviderPayload = (body: Pick<DDNSProviderBody, 'type' | 'credentials'>) =>
  http.post<{ ok: boolean; zones: import('./types').DDNSZone[] }>('/api/admin/ddns/providers/test', body).then((r) => r.data)

export const testDDNSProviderByID = (id: number, signal?: AbortSignal) =>
  http.post<{ ok: boolean; zones: import('./types').DDNSZone[] }>(`/api/admin/ddns/providers/${id}/test`, undefined, { signal }).then((r) => r.data)

export const listDDNSRecords = (serverId?: number, signal?: AbortSignal) =>
  http.get<{ records: import('./types').DDNSRecord[] }>('/api/admin/ddns/records', {
    params: serverId ? { server_id: serverId } : undefined,
    signal,
  }).then((r) => r.data.records || [])

export const createDDNSRecord = (body: DDNSRecordBody) =>
  http.post<{ record: import('./types').DDNSRecord }>('/api/admin/ddns/records', body).then((r) => r.data.record)

export const batchCreateDDNSRecords = (body: DDNSBatchBindBody) =>
  http.post<{ records: import('./types').DDNSRecord[] }>('/api/admin/ddns/records/batch', body).then((r) => r.data.records || [])

export const updateDDNSRecord = (id: number, body: Partial<DDNSRecordBody>) =>
  http.put<{ record: import('./types').DDNSRecord }>(`/api/admin/ddns/records/${id}`, body).then((r) => r.data.record)

export const deleteDDNSRecord = (id: number, deleteRemote = false) =>
  http.delete<{ ok: boolean; warning?: string }>(`/api/admin/ddns/records/${id}`, {
    params: deleteRemote ? { delete_remote: 'true' } : undefined,
  }).then((r) => r.data)

export const syncDDNSRecord = (id: number) =>
  http.post<{ ok: boolean; record: import('./types').DDNSRecord }>(`/api/admin/ddns/records/${id}/sync`).then((r) => r.data)
