import type { SSEMessage } from '../../../hooks/useSSE'
import type { Server } from '../../../lib/types'

export interface ServerLiveStatus {
  server_id: number
  online?: boolean
  load1?: number
  cpu_percent?: number
  mem_used?: number
  mem_total?: number
  swap_used?: number
  swap_total?: number
  disk_used?: number
  disk_total?: number
  uptime?: number
  config_dirty?: boolean
  agent_version?: string
  agent_has_update?: boolean
  agent_latest_version?: string
  singbox_installed?: boolean
  singbox_version?: string
  singbox_active?: boolean
  singbox_uptime?: number
  singbox_has_update?: boolean
  singbox_latest_version?: string
  traffic_available?: boolean
  traffic_upload_rate?: number
  traffic_download_rate?: number
  host_traffic_available?: boolean
  host_traffic_upload_rate?: number
  host_traffic_download_rate?: number
}

function isServerLiveStatus(value: unknown): value is ServerLiveStatus {
  if (!value || typeof value !== 'object') return false
  const data = value as Partial<ServerLiveStatus>
  return typeof data.server_id === 'number' && Number.isFinite(data.server_id)
}

export function parseServerLiveStatus(msg: SSEMessage): ServerLiveStatus | null {
  if (msg.kind !== 'server_status') return null
  return isServerLiveStatus(msg.data) ? msg.data : null
}

export function parseServerLiveStatuses(msg: SSEMessage): ServerLiveStatus[] {
  if (msg.kind === 'server_status') {
    return isServerLiveStatus(msg.data) ? [msg.data] : []
  }
  if (msg.kind === 'server_status_batch' && Array.isArray(msg.data)) {
    return msg.data.filter(isServerLiveStatus)
  }
  return []
}

export function applyServerLiveStatuses(servers: Server[], patches: ServerLiveStatus[]): Server[] {
  if (patches.length === 0) return servers
  const byID = new Map<number, ServerLiveStatus>()
  for (const patch of patches) byID.set(patch.server_id, patch)
  let changed = false
  const next = servers.map((server) => {
    const patch = byID.get(server.id)
    if (!patch) return server
    changed = true
    return mergeServerLiveStatus(server, patch)
  })
  return changed ? next : servers
}

export function mergeServerLiveStatus(server: Server, patch: ServerLiveStatus): Server {
  if (server.id !== patch.server_id) return server
  const next: Server = { ...server }
  if (typeof patch.online === 'boolean') next.online = patch.online
  if (typeof patch.load1 === 'number' && Number.isFinite(patch.load1)) next.load1 = patch.load1
  if (typeof patch.cpu_percent === 'number' && Number.isFinite(patch.cpu_percent)) next.cpu_percent = patch.cpu_percent
  if (typeof patch.mem_used === 'number' && Number.isFinite(patch.mem_used)) next.mem_used = patch.mem_used
  if (typeof patch.mem_total === 'number' && Number.isFinite(patch.mem_total)) next.mem_total = patch.mem_total
  if (typeof patch.swap_used === 'number' && Number.isFinite(patch.swap_used)) next.swap_used = patch.swap_used
  if (typeof patch.swap_total === 'number' && Number.isFinite(patch.swap_total)) next.swap_total = patch.swap_total
  if (typeof patch.disk_used === 'number' && Number.isFinite(patch.disk_used)) next.disk_used = patch.disk_used
  if (typeof patch.disk_total === 'number' && Number.isFinite(patch.disk_total)) next.disk_total = patch.disk_total
  if (typeof patch.uptime === 'number' && Number.isFinite(patch.uptime)) next.uptime = patch.uptime
  if (typeof patch.config_dirty === 'boolean') next.config_dirty = patch.config_dirty
  if (typeof patch.agent_version === 'string') next.agent_version = patch.agent_version
  if (typeof patch.agent_has_update === 'boolean') next.agent_has_update = patch.agent_has_update
  if (typeof patch.agent_latest_version === 'string') next.agent_latest_version = patch.agent_latest_version
  if (typeof patch.singbox_installed === 'boolean') next.singbox_installed = patch.singbox_installed
  if (typeof patch.singbox_version === 'string') next.singbox_version = patch.singbox_version
  if (typeof patch.singbox_active === 'boolean') next.singbox_active = patch.singbox_active
  if (typeof patch.singbox_uptime === 'number' && Number.isFinite(patch.singbox_uptime)) next.singbox_uptime = patch.singbox_uptime
  if (typeof patch.singbox_has_update === 'boolean') next.singbox_has_update = patch.singbox_has_update
  if (typeof patch.singbox_latest_version === 'string') next.singbox_latest_version = patch.singbox_latest_version
  if (typeof patch.traffic_available === 'boolean') next.traffic_available = patch.traffic_available
  if (typeof patch.traffic_upload_rate === 'number' && Number.isFinite(patch.traffic_upload_rate)) next.traffic_upload_rate = patch.traffic_upload_rate
  if (typeof patch.traffic_download_rate === 'number' && Number.isFinite(patch.traffic_download_rate)) next.traffic_download_rate = patch.traffic_download_rate
  if (typeof patch.host_traffic_available === 'boolean') next.host_traffic_available = patch.host_traffic_available
  if (typeof patch.host_traffic_upload_rate === 'number' && Number.isFinite(patch.host_traffic_upload_rate)) next.host_traffic_upload_rate = patch.host_traffic_upload_rate
  if (typeof patch.host_traffic_download_rate === 'number' && Number.isFinite(patch.host_traffic_download_rate)) next.host_traffic_download_rate = patch.host_traffic_download_rate
  return next
}
