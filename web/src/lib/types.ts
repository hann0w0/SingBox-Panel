// Types mirror the Go API responses (internal/domain/model + handlers).

export type Role = 'admin' | 'user'
export type TrafficCalcMode = 'both' | 'download' | 'max'
export type HostTrafficCalcMode = 'both' | 'upload' | 'download' | 'max'

export interface UserTrafficQuota {
  limit: number
  used: number
  upload: number
  download: number
  reset_day: number
  calc_mode: TrafficCalcMode
  cycle_start?: string | null
  next_reset?: string | null
  exceeded: boolean
}

export interface User {
  id: number
  email: string
  role: Role
  server_ids: number[]
  inbound_ids: number[]
  node_count?: number
  expire_at: string | null
  /** Opt-in capability for inbound → private-outbound derived nodes. */
  forwarding_enabled: boolean
  enabled: boolean
  last_login_at?: string | null
  last_login_ip?: string
  last_sub_at?: string | null
  last_sub_ip?: string
  last_sub_client?: string
  last_sub_ua?: string
  sub_fetch_count?: number
  // Subscription activity is only present in admin responses.
  sub_fetches_24h?: number
  sub_ips_24h?: number
  // Attributed traffic of the last 30 days (multi-user inbounds only).
  traffic_upload_30d?: number
  traffic_download_30d?: number
  traffic_limit?: number
  traffic_reset_day?: number
  traffic_calc_mode?: TrafficCalcMode
  traffic_reset_at?: string | null
  traffic_quota?: UserTrafficQuota | null
  // sub_token intentionally absent: the API never returns it (see model.User).
  // Subscription URLs come from the current-user or admin user-detail endpoints.
  created_at: string
  updated_at: string
}

export interface Server {
  id: number
  name: string
  address: string
  remark: string
  region: string
  online: boolean
  last_seen: string | null
  hostname: string
  os: string
  arch: string
  kernel: string
  cpu_model?: string
  cpu_cores?: number
  virtualization?: string
  public_ip: string
  public_ipv6?: string
  public_ipv4_updated_at?: string
  public_ipv6_updated_at?: string
  ipv4_available?: boolean
  ipv6_available?: boolean
  agent_version: string
  agent_has_update?: boolean
  agent_latest_version?: string
  singbox_installed: boolean
  singbox_version: string
  singbox_active: boolean
  singbox_uptime?: number
  singbox_has_update?: boolean
  singbox_latest_version?: string
  uptime: number
  load1: number
  cpu_percent?: number
  mem_used: number
  mem_total: number
  swap_used?: number
  swap_total?: number
  disk_used?: number
  disk_total?: number
  final_outbound: string
  log_level?: string
  config_dirty?: boolean
  traffic_available?: boolean
  traffic_upload_rate?: number
  traffic_download_rate?: number
  traffic_reset_day?: number
  host_traffic_available?: boolean
  host_traffic_upload?: number
  host_traffic_download?: number
  host_traffic_upload_rate?: number
  host_traffic_download_rate?: number
  host_traffic_interfaces?: string
  host_traffic_limit?: number
  host_traffic_reset_day?: number
  host_traffic_reset_hour?: number
  host_traffic_timezone?: string
  host_traffic_calc_mode?: HostTrafficCalcMode
  host_traffic_adjust_upload?: number
  host_traffic_adjust_download?: number
  host_traffic_adjust_cycle?: string
  config_mode: 'managed' | 'raw' | ''
  config_initialized?: boolean
  has_config_overlay?: boolean
  agent_url: string
  inbounds?: Inbound[]
  created_at: string
  updated_at: string
}

export type TrafficRange = '15m' | '30m' | '1h' | '6h' | '12h' | '24h' | '7d' | '30d'

export interface TrafficPoint {
  time: string
  upload: number
  download: number
  upload_rate: number
  download_rate: number
  tcp_connections: number
  udp_connections: number
}

export interface TrafficPortUser {
  user_id: number
  email: string
  upload: number
  download: number
}

export interface TrafficPortSeries {
  inbound_id: number
  tag: string
  port: number
  type: string
  multi_user?: boolean
  upload: number
  download: number
  points: TrafficPoint[]
  users?: TrafficPortUser[]
}

export interface TrafficSeries {
  available: boolean
  range: TrafficRange
  step_seconds: number
  timezone?: string
  traffic_reset_day: number
  updated_at: string | null
  upload: number
  download: number
  peak_upload_rate?: number
  peak_download_rate?: number
  unattributed_upload?: number
  unattributed_download?: number
  upload_rate: number
  download_rate: number
  tcp_connections: number
  udp_connections: number
  points: TrafficPoint[]
  ports: TrafficPortSeries[]
}

export interface HostTrafficSeries {
  available: boolean
  range: TrafficRange
  step_seconds: number
  timezone: string
  updated_at: string | null
  interfaces: string[]
  upload_rate: number
  download_rate: number
  peak_upload_rate: number
  peak_download_rate: number
  total_upload: number
  total_download: number
  cycle_start: string
  next_reset: string
  cycle_upload: number
  cycle_download: number
  cycle_used: number
  limit: number
  reset_day: number
  reset_hour?: number
  calc_mode: HostTrafficCalcMode
  adjust_upload: number
  adjust_download: number
  usage_percent: number
  exceeded: boolean
  points: TrafficPoint[]
}

export type LatencyProbeType = 'tcp' | 'icmp' | 'http'

export interface LatencyTask {
  id: number
  name: string
  type: LatencyProbeType
  target: string
  interval_sec: number
  all_servers: boolean
  server_ids: number[]
  enabled: boolean
  created_at: string
  updated_at: string
}

export interface NotificationSettings {
  enabled: boolean
  telegram_enabled: boolean
  telegram_bot_token_set: boolean
  telegram_chat_id: string
  telegram_api_base: string
  webhook_enabled: boolean
  webhook_url: string
  webhook_secret_set: boolean
  server_offline_enabled: boolean
  offline_grace_minutes: number
  latency_down_enabled: boolean
  latency_grace_minutes: number
  traffic_alert_enabled: boolean
  traffic_threshold_percent: number
  notify_recovery: boolean
  message_template: string
}

export interface LatencyPoint {
  time: string
  latency_ms: number
  min_ms?: number
  max_ms?: number
  p25_ms?: number
  p75_ms?: number
  loss: boolean
  loss_rate?: number
}

export interface LatencySeries {
  task_id: number
  name: string
  type: LatencyProbeType
  target: string
  interval_sec: number
  latest_ms: number
  avg_ms: number
  min_ms: number
  max_ms: number
  loss_rate: number
  sample_count: number
  points: LatencyPoint[]
}

export interface ServerLatencyResponse {
  range: TrafficRange
  window_start?: string
  window_end?: string
  bucket_sec?: number
  series: LatencySeries[]
}

export interface LiveLatencySample {
  task_id: number
  time: string
  latency_ms: number
  loss: boolean
}

export interface LiveLatencyEvent {
  seq: number
  server_id: number
  samples: LiveLatencySample[]
}

export type UserTrafficRange = '24h' | '7d' | '30d'

export interface UserTrafficInbound {
  server_id: number
  server_name: string
  inbound_id: number
  tag: string
  port: number
  type: string
  deleted: boolean
  upload: number
  download: number
}

export interface UserTrafficSeries {
  range: UserTrafficRange
  step_seconds: number
  timezone: string
  upload: number
  download: number
  points: TrafficPoint[]
  inbounds: UserTrafficInbound[]
}

export type DDNSProviderType = 'cloudflare' | 'dnspod' | 'aliyun' | 'huaweicloud'
export type DDNSRecordMode = 'ipv4' | 'ipv6' | 'dual'

export interface DDNSZone {
  id: string
  name: string
}

export interface DDNSProvider {
  id: number
  name: string
  type: DDNSProviderType
  default_zone: string
  is_default: boolean
  has_credentials: boolean
  credential_hint: string
  region?: string
  endpoint?: string
  record_count: number
  created_at: string
  updated_at: string
}

export interface DDNSRecord {
  id: number
  server_id: number
  provider_id: number
  zone: string
  domain: string
  record_mode: DDNSRecordMode
  ttl: number
  proxied: boolean
  sync_server_address: boolean
  enabled: boolean
  last_ipv4: string
  last_ipv6: string
  status: 'pending' | 'synced' | 'error' | 'disabled'
  last_error?: string
  last_synced_at?: string | null
  created_at: string
  updated_at: string
  server_name: string
  server_online: boolean
  server_address: string
  server_public_ip: string
  server_public_ipv6: string
  provider_name: string
  provider_type: DDNSProviderType | ''
}

export type InboundType =
  | 'shadowsocks'
  | 'snell'
  | 'vless'
  | 'anytls'
  | 'vmess'
  | 'tuic'
  | 'trojan'
  | 'hysteria2'
  | 'socks'
  | 'mixed'
  | 'http'
  | 'tun'
  | 'direct'
  | 'redirect'
  | 'tproxy'

export interface RealitySettings {
  enabled?: boolean
  handshake_server?: string
  handshake_server_port?: number
  private_key?: string
  public_key?: string
  short_id?: string[]
  max_time_difference?: string
}

export interface TLSSettings {
  enabled?: boolean
  server_name?: string
  alpn?: string[]
  self_signed?: boolean
  certificate?: string
  key?: string
  certificate_path?: string
  key_path?: string
  acme_domain?: string
  acme_email?: string
  reality?: RealitySettings
  insecure?: boolean
  fingerprint?: string
}

export interface TransportSettings {
  type?: string // '' (tcp) | ws | httpupgrade | grpc | http | quic
  path?: string
  method?: string
  service_name?: string
  host?: string | string[]
  headers?: Record<string, string | string[]>
  max_early_data?: number
  early_data_header?: string
}

export interface FallbackSettings {
  server?: string
  server_port?: number
}

export interface InboundSettings {
  listen?: string
  ipv6_only?: boolean
  server?: string
  client_port?: number
  method?: string
  ss_server_psk?: string
  flow?: string
  packet_encoding?: string
  vmess_security?: string
  vmess_alter_id?: number
  up_mbps?: number
  down_mbps?: number
  obfs_type?: string
  obfs_password?: string
  gecko_min_packet_size?: number
  gecko_max_packet_size?: number
  ignore_client_bandwidth?: boolean
  congestion_control?: string
  auth_timeout?: string
  zero_rtt_handshake?: boolean
  heartbeat?: string
  tuic_udp_relay_mode?: string
  anytls_udp_over_stream?: boolean
  trojan_fallback?: FallbackSettings
  snell_version?: number
  snell_psk?: string
  snell_reuse?: boolean
  snell_network?: string
  snell_obfs_mode?: string
  snell_obfs_host?: string
  snell_mode?: string
  // single-credential mode
  single_user?: boolean
  multi_user?: boolean
  username?: string
  uuid?: string
  password?: string
  http_path?: string
  http_headers?: Record<string, string | string[]>
  transport?: TransportSettings
  tls?: TLSSettings
  raw?: Record<string, unknown>
}

// OutboundType is a routing target protocol (plus "direct").
export type OutboundType =
  | 'direct'
  | 'shadowsocks'
  | 'snell'
  | 'socks'
  | 'http'
  | 'tuic'
  | 'trojan'
  | 'anytls'
  | 'vless'
  | 'vmess'
  | 'hysteria2'

export interface OutboundSettings {
  server?: string
  server_port?: number
  username?: string
  uuid?: string
  password?: string
  settings?: InboundSettings
}

export interface Outbound {
  id: number
  server_id: number
  tag: string
  type: OutboundType
  settings: OutboundSettings
  remark: string
  sort: number
  // Set when the outbound was imported from a panel node and follows it.
  source_kind?: 'inbound' | 'custom_node'
  source_id?: number
}

// RuleMatch mirrors singbox.RuleInput match fields plus arbitrary schema fields.
export interface RuleMatch {
  action?: 'route' | 'sniff' | 'reject' | 'hijack-dns' | 'resolve' | 'route-options'
  auth_user?: string[]
  inbound?: string[]
  domain?: string[]
  domain_suffix?: string[]
  domain_keyword?: string[]
  domain_regex?: string[]
  ip_cidr?: string[]
  ip_is_private?: boolean
  source_ip_cidr?: string[]
  source_ip_is_private?: boolean
  port?: number[]
  port_range?: string[]
  source_port?: number[]
  source_port_range?: string[]
  protocol?: string[]
  sniffer?: string[]
  method?: 'default' | 'drop' | 'reply'
  network?: string[]
  ip_version?: number
  client?: string[]
  process_name?: string[]
  process_path?: string[]
  process_path_regex?: string[]
  package_name?: string[]
  clash_mode?: string
  invert?: boolean
  override_address?: string
  override_port?: number
  rule_set?: string[]
  rule_set_ip_cidr_match_source?: boolean
  rule_set_ip_cidr_accept_empty?: boolean
  [key: string]: unknown
}

export interface RouteRule {
  id: number
  server_id: number
  sort: number
  match: RuleMatch
  outbound: string
  remark: string
  enabled: boolean
}

export interface RuleSet {
  id: number
  tag: string
  type: 'remote' | 'local'
  format: 'binary' | 'source'
  url?: string
  path?: string
  download_detour?: string
  assigned?: boolean
  server_ids?: number[]
  update_interval?: string
  created_at?: string
  updated_at?: string
}

export interface Inbound {
  id: number
  server_id: number
  tag: string
  type: InboundType
  listen_port: number
  enabled: boolean
  settings: InboundSettings
  remark: string
  sort?: number
  created_at: string
  updated_at: string
}

export interface Overview {
  servers_total: number
  servers_online: number
  users_total: number
  users_enabled: number
  users_expiring: number
  inbounds_total: number
  outbounds_total: number
  rules_total: number
  cpu_percent: number
  mem_used: number
  mem_total: number
  mem_percent: number
  uptime_seconds: number
  today_traffic_upload?: number
  today_traffic_download?: number
  today_traffic_total?: number
}

export interface InboundBrief {
  tag: string
  type: string
  listen_port: number
}

export interface StatusData {
  singbox_installed: boolean
  singbox_version: string
  service_active: boolean
  service_enabled: boolean
  has_config?: boolean
  inbounds?: InboundBrief[]
  hostname?: string
  os?: string
  arch?: string
  kernel?: string
  public_ip?: string
  load1?: number
  mem_used?: number
  mem_total?: number
  uptime?: number
}

export interface RemoteConfig {
  source?: 'panel' | 'remote'
  path: string
  exists: boolean
  raw: string
  inbounds?: InboundBrief[]
}
