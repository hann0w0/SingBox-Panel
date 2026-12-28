import { useEffect, useId, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { Check, ChevronDown, Eye, EyeOff, Info, X } from 'lucide-react'
import { EditorModeToggle } from '../../../components/EditorModeToggle'
import { JsonCodeEditor } from '../../../components/JsonCodeEditor'
import { SchemaFieldList } from '../../../components/SchemaFormFields'
import { Alert } from '../../../components/ui/alert'
import { Button } from '../../../components/ui/button'
import { Dialog, DialogContent, DialogTitle } from '../../../components/ui/dialog'
import { Input } from '../../../components/ui/input'
import { Label } from '../../../components/ui/label'
import { Popover, PopoverContent, PopoverTrigger } from '../../../components/ui/popover'
import { Segmented } from '../../../components/ui/segmented'
import { Switch } from '../../../components/ui/switch'
import { Tooltip, TooltipContent, TooltipProvider, TooltipTrigger } from '../../../components/ui/tooltip'
import { createInbound, updateInbound } from '../../../lib/api'
import { applyWithToast } from '../../../lib/configApply'
import {
  cloneJson,
  inboundSettingsToNativeJson,
  nativeJsonToInboundSettings,
  pickPopulatedSchemaProps,
  resolveVariantProperties,
  useSingboxSchemas,
  validateObjectBySchema,
  type JSONSchema,
} from '../../../lib/singboxSchema'
import type { Inbound, InboundSettings, InboundType, RealitySettings } from '../../../lib/types'
import { INBOUND_PROTOCOL_TYPES, toProtocolOptions } from '../../../lib/protocols'
import { cn, isValidSS2022Key, randomBase64, randomHex, randomUUID, SHADOWSOCKS_METHODS, ss2022KeyLen } from '../../../lib/util'
import '../../../styles/forms.css'
import '../../../styles/inbound-editor.css'

export const TYPES: { value: InboundType; label: string }[] = toProtocolOptions(INBOUND_PROTOCOL_TYPES)

const WS_TYPES = new Set<InboundType>(['vless', 'vmess', 'trojan'])
const REALITY_TYPES = new Set<InboundType>(['vless', 'vmess'])
const TLS_REQUIRED = new Set<InboundType>(['trojan', 'hysteria2', 'tuic', 'anytls'])
const NO_TLS = new Set<InboundType>(['shadowsocks', 'snell', 'socks', 'mixed', 'tun', 'direct', 'redirect', 'tproxy'])
const HAS_BANDWIDTH = new Set<InboundType>(['hysteria2'])
const EXTENDED_TRANSPORTS = new Set(['ws', 'httpupgrade', 'grpc', 'http', 'quic'])
const SCHEMA_INBOUND_PRIMARY_PROTO_KEYS = new Set([
  'interface_name', 'address', 'mtu', 'stack', 'auto_route', 'strict_route',
  'network', 'override_address', 'override_port',
])
const SCHEMA_TLS_STANDARD_KEYS = new Set([
  'enabled', 'server_name', 'alpn', 'certificate_path', 'key_path', 'reality', 'acme', 'certificate_provider',
])
const SCHEMA_INBOUND_TOP_EXCLUDES = new Set([
  'type', 'tag', 'listen', 'listen_port', 'flow', 'packet_encoding', 'method', 'password',
  'up_mbps', 'down_mbps', 'ignore_client_bandwidth', 'obfs', 'congestion_control',
  'auth_timeout', 'zero_rtt_handshake', 'heartbeat', 'version', 'psk', 'obfs_mode', 'mode',
  'fallback', 'tls', 'transport',
  'sniff', 'sniff_override_destination', 'domain_strategy',
])

function compactMultiplexSchema(schema: JSONSchema): JSONSchema {
  if (!schema.properties) return schema
  const { enabled, padding } = schema.properties
  return {
    ...schema,
    properties: {
      ...(enabled ? { enabled } : {}),
      ...(padding ? { padding } : {}),
    },
  }
}
// Which credential a single-user inbound presents.
const UUID_TYPES = new Set<InboundType>(['vless', 'vmess', 'tuic'])
const PW_TYPES = new Set<InboundType>(['trojan', 'hysteria2', 'anytls', 'tuic'])
const MULTI_USER_TYPES = new Set<InboundType>(['shadowsocks', 'vless', 'anytls', 'vmess', 'tuic', 'trojan', 'hysteria2'])
const SS2022_CHACHA_METHOD = '2022-blake3-chacha20-poly1305'
const SS_MULTI_USER_ERROR = '此加密方式不支持多用户，请关闭“单端口多用户”或改用 SS2022 AES 加密方式'
const DURATION_RE = /^\+?(?:(?:\d+(?:\.\d*)?|\.\d+)(?:ns|us|µs|μs|ms|s|m|h))+$/
const DURATION_PART_RE = /(\d+(?:\.\d*)?|\.\d+)(ns|us|µs|μs|ms|s|m|h)/g
const DURATION_SCALE: Record<string, number> = { ns: 1e-9, us: 1e-6, 'µs': 1e-6, 'μs': 1e-6, ms: 1e-3, s: 1, m: 60, h: 3600 }

const VMESS_SECURITIES = ['auto', 'none', 'zero', 'aes-128-gcm', 'chacha20-poly1305', 'aes-128-cfb']

type FormVals = Record<string, any>

export interface FormSelectOption<T extends string | number = string> {
  value: T
  label: ReactNode
  disabled?: boolean
}

export function FormSelect<T extends string | number = string>({
  id,
  'aria-label': ariaLabel,
  value,
  options,
  onChange,
  placeholder,
  disabled,
  allowClear,
  className,
}: {
  id?: string
  'aria-label'?: string
  value?: T | null
  options: FormSelectOption<T>[]
  onChange?: (value: T | undefined) => void
  placeholder?: string
  disabled?: boolean
  allowClear?: boolean
  className?: string
}) {
  const [open, setOpen] = useState(false)
  const selected = options.find((opt) => opt.value === value)
  const hasValue = value !== undefined && value !== null && value !== ''

  return (
    <Popover open={open && !disabled} onOpenChange={(next) => { if (!disabled) setOpen(next) }}>
      <PopoverTrigger asChild>
        <button
          id={id}
          type="button"
          role="combobox"
          aria-label={ariaLabel}
          aria-expanded={open && !disabled}
          aria-haspopup="listbox"
          disabled={disabled}
          className={cn(
            'ui-select-selector flex h-9 w-full items-center justify-between gap-2 rounded-lg border border-[var(--inbound-line-strong,var(--console-border-strong))] bg-[var(--inbound-field,var(--console-container))] px-3 text-left text-[13.5px] text-[var(--inbound-ink,var(--console-ink))] shadow-xs outline-none transition-[border-color,box-shadow] disabled:cursor-not-allowed disabled:opacity-50',
            className,
          )}
        >
          <span className={cn('min-w-0 flex-1 truncate', !selected && 'text-[var(--inbound-faint,var(--console-faint))]')}>
            {selected ? selected.label : (placeholder ?? '')}
          </span>
          <span className="flex shrink-0 items-center gap-1">
            {allowClear && hasValue && !disabled && (
              <span
                role="button"
                tabIndex={-1}
                aria-label="清空"
                className="inline-flex size-4 items-center justify-center rounded text-[var(--console-faint)] hover:text-[var(--console-ink)]"
                onClick={(e) => {
                  e.stopPropagation()
                  onChange?.(undefined)
                }}
              >
                <X className="size-3.5" />
              </span>
            )}
            <ChevronDown className="size-4 text-[var(--console-faint)]" />
          </span>
        </button>
      </PopoverTrigger>
      <PopoverContent align="start" className="w-[var(--radix-popover-trigger-width)] min-w-[160px] p-1">
        <div role="listbox" className="max-h-60 overflow-y-auto">
          {options.length === 0 ? (
            <div className="px-2 py-2 text-center text-xs text-muted-foreground">暂无选项</div>
          ) : (
            options.map((opt) => {
              const isSelected = opt.value === value
              return (
                <button
                  key={String(opt.value)}
                  type="button"
                  role="option"
                  aria-selected={isSelected}
                  aria-disabled={opt.disabled || undefined}
                  disabled={opt.disabled}
                  className={cn(
                    'flex w-full items-center justify-between gap-2 rounded-sm px-2 py-1.5 text-left text-[13px] outline-none hover:bg-accent hover:text-accent-foreground disabled:pointer-events-none disabled:opacity-50',
                    isSelected && 'bg-accent/60 font-medium',
                  )}
                  onClick={() => {
                    if (opt.disabled) return
                    onChange?.(opt.value)
                    setOpen(false)
                  }}
                >
                  <span className="truncate">{opt.label}</span>
                  {isSelected && <Check className="size-3.5 shrink-0" />}
                </button>
              )
            })
          )}
        </div>
      </PopoverContent>
    </Popover>
  )
}

export function NumberInput({
  id,
  'aria-label': ariaLabel,
  value,
  onChange,
  min,
  max,
  precision,
  placeholder,
  disabled,
  className,
}: {
  id?: string
  'aria-label'?: string
  value?: number
  onChange?: (value: number | undefined) => void
  min?: number
  max?: number
  precision?: number
  placeholder?: string
  disabled?: boolean
  className?: string
}) {
  return (
    <Input
      id={id}
      type="number"
      aria-label={ariaLabel}
      min={min}
      max={max}
      step={precision === 0 ? 1 : undefined}
      placeholder={placeholder}
      disabled={disabled}
      className={cn('ui-input h-9', className)}
      value={value === undefined || value === null || Number.isNaN(value) ? '' : String(value)}
      onChange={(e) => {
        const raw = e.target.value
        if (raw === '') {
          onChange?.(undefined)
          return
        }
        const n = Number(raw)
        if (!Number.isNaN(n)) {
          onChange?.(precision === 0 ? Math.trunc(n) : n)
        }
      }}
    />
  )
}

export function PasswordInput({
  id,
  'aria-label': ariaLabel,
  value,
  onChange,
  placeholder,
  autoComplete,
  disabled,
  className,
}: {
  id?: string
  'aria-label'?: string
  value?: string
  onChange?: (value: string) => void
  placeholder?: string
  autoComplete?: string
  disabled?: boolean
  className?: string
}) {
  const [visible, setVisible] = useState(false)
  return (
    <div className={cn('relative flex items-center', className)}>
      <Input
        id={id}
        type={visible ? 'text' : 'password'}
        aria-label={ariaLabel}
        value={value ?? ''}
        onChange={(e) => onChange?.(e.target.value)}
        placeholder={placeholder}
        autoComplete={autoComplete}
        disabled={disabled}
        className="ui-input h-9 pr-8"
      />
      <button
        type="button"
        aria-label={visible ? '隐藏密码' : '显示密码'}
        disabled={disabled}
        className="absolute right-2 inline-flex size-6 items-center justify-center rounded text-[var(--console-faint)] hover:text-[var(--console-ink)] disabled:pointer-events-none"
        onClick={() => setVisible((v) => !v)}
      >
        {visible ? <EyeOff className="size-4" /> : <Eye className="size-4" />}
      </button>
    </div>
  )
}

function ClearableInput({
  id,
  value,
  onChange,
  placeholder,
  spellCheck,
  disabled,
  className,
}: {
  id?: string
  value?: string
  onChange?: (value: string) => void
  placeholder?: string
  spellCheck?: boolean
  disabled?: boolean
  className?: string
}) {
  const str = value ?? ''
  return (
    <div className="relative flex items-center">
      <Input
        id={id}
        value={str}
        onChange={(e) => onChange?.(e.target.value)}
        placeholder={placeholder}
        spellCheck={spellCheck}
        disabled={disabled}
        className={cn('ui-input h-9', str ? 'pr-8' : '', className)}
      />
      {str && !disabled && (
        <button
          type="button"
          aria-label="清空"
          className="absolute right-2 inline-flex size-5 items-center justify-center rounded text-[var(--console-faint)] hover:text-[var(--console-ink)]"
          onClick={() => onChange?.('')}
        >
          <X className="size-3.5" />
        </button>
      )}
    </div>
  )
}

export function FormFieldItem({
  id,
  label,
  required,
  error,
  extra,
  className,
  children,
}: {
  id?: string
  label: ReactNode
  required?: boolean
  error?: string
  extra?: ReactNode
  className?: string
  children: ReactNode
}) {
  return (
    <div className={cn('ui-form-item flex min-w-0 flex-col', error && 'ui-form-item-has-error', className)}>
      <div className="ui-form-item-label pb-1.5">
        <Label htmlFor={id} className="inline-flex items-center gap-1 text-[13px] font-medium leading-[18px] text-[var(--inbound-muted,var(--console-muted))]">
          {label}
          {required && <span className="ui-required" aria-hidden="true">*</span>}
        </Label>
      </div>
      <div className="min-w-0">{children}</div>
      {error && (
        <div role="alert" className="ui-form-item-explain mt-1 text-[11.5px] text-[var(--console-error)]">
          {error}
        </div>
      )}
      {extra && (
        <div className="ui-form-item-extra mt-1 text-[11.5px] text-[var(--inbound-faint,var(--console-faint))]">
          {extra}
        </div>
      )}
    </div>
  )
}

export function SwitchFieldRow({
  id,
  label,
  checked,
  onCheckedChange,
  disabled,
  error,
  ariaLabel,
  className,
}: {
  id?: string
  label: ReactNode
  checked: boolean
  onCheckedChange: (checked: boolean) => void
  disabled?: boolean
  error?: string
  ariaLabel?: string
  className?: string
}) {
  return (
    <div className={cn('ui-form-item fm-switch', error && 'ui-form-item-has-error', className)}>
      <div className="ui-form-item-row">
        <div className="ui-form-item-label">
          <label htmlFor={id}>{label}</label>
        </div>
        <div className="ui-form-item-control">
          <Switch
            id={id}
            aria-label={ariaLabel}
            checked={checked}
            disabled={disabled}
            onCheckedChange={onCheckedChange}
          />
        </div>
      </div>
      {error && (
        <div role="alert" className="ui-form-item-explain pb-2 text-[11.5px] text-[var(--console-error)]">
          {error}
        </div>
      )}
    </div>
  )
}

function parseALPN(value: unknown): string[] | undefined {
  if (typeof value !== 'string') return undefined
  const values = value.split(',').map((item) => item.trim()).filter(Boolean)
  return values.length ? [...new Set(values)] : undefined
}

// validateDuration accepts the Go duration subset the panel stores.
export function validateDuration(value: unknown, allowZero = false): string | undefined {
  const text = typeof value === 'string' ? value.trim() : ''
  if (!text || (allowZero && text === '0')) return undefined
  if (!DURATION_RE.test(text)) return '请输入时长，例如 1m'
  let seconds = 0
  for (const match of text.matchAll(DURATION_PART_RE)) {
    seconds += Number(match[1]) * (DURATION_SCALE[match[2]] ?? 0)
  }
  return seconds > 0 || allowZero ? undefined : '时长必须大于 0，例如 1m'
}

function randomPort(): number {
  return Math.floor(Math.random() * 50000) + 10000
}

function supportsMultiUser(type: InboundType, method?: string): boolean {
  if (!MULTI_USER_TYPES.has(type)) return false
  if (type === 'shadowsocks') return method === '2022-blake3-aes-128-gcm' || method === '2022-blake3-aes-256-gcm'
  return true
}

export function toForm(ib: Inbound | null): FormVals {
  if (!ib) {
    return {
      type: 'shadowsocks',
      listen_port: randomPort(),
      server: '',
      client_port: undefined,
      listen_mode: 'all',
      enabled: true,
      flow: 'xtls-rprx-vision',
      method: '2022-blake3-aes-128-gcm',
      vmess_security: 'auto',
      vmess_alter_id: 0,
      congestion_control: 'cubic',
      auth_timeout: '3s',
      zero_rtt_handshake: false,
      heartbeat: '10s',
      tls_mode: 'reality',
      tls_insecure: true,
      // REALITY camouflage target is the operator's choice — do not prefill one.
      reality_handshake_server: undefined,
      reality_handshake_port: undefined,
      reality_max_time_difference: undefined,
      transport_type: 'tcp',
      snell_version: 5,
      snell_obfs_mode: 'none',
      snell_mode: '',
      multi_user: false,
    }
  }
  const s = ib.settings || {}
  const tls = s.tls || {}
  let tls_mode = 'none'
  if (tls.reality?.enabled) tls_mode = 'reality'
  else if (tls.acme_domain) tls_mode = 'acme'
  else if (tls.self_signed) tls_mode = 'self'
  else if (tls.enabled) tls_mode = 'tls'
  return {
    type: ib.type,
    tag: ib.tag,
    listen_port: ib.listen_port,
    server: s.server ?? '',
    client_port: s.client_port || undefined,
    listen_mode: s.ipv6_only ? 'ipv6' : s.listen === '0.0.0.0' ? 'ipv4' : s.listen === '127.0.0.1' || s.listen === '::1' ? 'local' : 'all',
    enabled: ib.enabled,
    // Keep invalid ChaCha opt-ins visible until the administrator fixes them.
    multi_user: !!s.multi_user && (supportsMultiUser(ib.type, s.method) || (ib.type === 'shadowsocks' && s.method === SS2022_CHACHA_METHOD)),
    username: s.username ?? '',
    uuid: s.uuid ?? '',
    password: s.password ?? '',
    ss_psk: s.ss_server_psk ?? '',
    flow: s.flow ?? '',
    method: s.method ?? '2022-blake3-aes-128-gcm',
    vmess_security: s.vmess_security ?? 'auto',
    vmess_alter_id: s.vmess_alter_id ?? 0,
    up_mbps: s.up_mbps,
    down_mbps: s.down_mbps,
    obfs_password: s.obfs_password,
    congestion_control: s.congestion_control ?? 'cubic',
    auth_timeout: s.auth_timeout ?? '3s',
    zero_rtt_handshake: s.zero_rtt_handshake ?? false,
    heartbeat: s.heartbeat ?? '10s',
    trojan_fallback_server: s.trojan_fallback?.server,
    trojan_fallback_port: s.trojan_fallback?.server_port,
    snell_version: s.snell_version ?? 5,
    snell_psk: s.snell_psk ?? '',
    snell_obfs_mode: s.snell_obfs_mode ?? 'none',
    snell_mode: s.snell_mode === 'default' ? '' : (s.snell_mode ?? ''),
    obfs_type: s.obfs_type ?? '',
    ignore_client_bandwidth: s.ignore_client_bandwidth ?? false,
    gecko_min_packet_size: s.gecko_min_packet_size ?? undefined,
    gecko_max_packet_size: s.gecko_max_packet_size ?? undefined,
    tls_mode,
    tls_alpn: tls.alpn?.join(', ') || (ib?.type === 'tuic' ? 'h3' : undefined),
    reality_handshake_server: tls.reality?.handshake_server || undefined,
    reality_handshake_port: tls.reality?.handshake_server_port || undefined,
    reality_max_time_difference: tls.reality?.max_time_difference ?? '',
    tls_server_name: tls.reality?.enabled && tls.server_name === tls.reality.handshake_server ? undefined : tls.server_name,
    tls_cert_path: tls.certificate_path,
    tls_key_path: tls.key_path,
    // Preserve explicit choice on existing certificate-file inbounds; default
    // to skipping client verification when switching another mode to cert files.
    tls_insecure: tls_mode === 'tls' ? !!tls.insecure : true,
    acme_domain: tls.acme_domain,
    acme_email: tls.acme_email,
    transport_type: EXTENDED_TRANSPORTS.has(s.transport?.type ?? '') ? s.transport!.type : 'tcp',
    ws_path: s.transport?.path,
    ws_host: transportHost(s.transport?.headers),
    max_early_data: s.transport?.max_early_data,
    early_data_header: s.transport?.early_data_header,
    tls_fingerprint: tls.fingerprint,
    packet_encoding: s.packet_encoding ?? 'xudp',
    anytls_udp_over_stream: s.anytls_udp_over_stream ?? false,
  }
}

function transportHost(headers: Record<string, string | string[]> | undefined): string {
  const value = Object.entries(headers ?? {}).find(([key]) => key.toLowerCase() === 'host')?.[1]
  return Array.isArray(value) ? value[0] ?? '' : value ?? ''
}

// Build settings, preserving generated secrets from `base` (edit case) and
// merging any schema-driven raw sing-box fields without losing complex parameters.
export function assembleSettings(
  base: InboundSettings,
  v: FormVals,
  type: InboundType,
  extraRaw?: Record<string, unknown>,
): InboundSettings {
  const s: InboundSettings = JSON.parse(JSON.stringify(base || {}))
  if (v.listen_mode !== undefined) {
    const originalMode = base.ipv6_only ? 'ipv6' : base.listen === '0.0.0.0' ? 'ipv4' : base.listen === '127.0.0.1' || base.listen === '::1' ? 'local' : 'all'
    s.listen = v.listen_mode === originalMode && base.listen ? base.listen : ({ all: '::', ipv4: '0.0.0.0', ipv6: '::', local: '127.0.0.1' } as Record<string, string>)[v.listen_mode] || '::'
    s.ipv6_only = v.listen_mode === 'ipv6'
  }
  if (extraRaw && typeof extraRaw.listen === 'string' && extraRaw.listen !== base.raw?.listen) {
    s.listen = extraRaw.listen
  }
  if (type === 'tun') {
    delete s.server
    delete s.client_port
  } else {
    if (typeof v.server === 'string') s.server = v.server.trim()
    const clientPort = Number(v.client_port)
    if (Number.isInteger(clientPort) && clientPort >= 1 && clientPort <= 65535) {
      s.client_port = clientPort
    } else {
      delete s.client_port
    }
  }

  // Multi-user is explicit and capability-gated. Snell and legacy
  // Shadowsocks always retain their stable shared credential.
  s.multi_user = !!v.multi_user && supportsMultiUser(type, v.method)
  s.single_user = !s.multi_user
  if (UUID_TYPES.has(type)) s.uuid = v.uuid || s.uuid
  if (PW_TYPES.has(type)) s.password = v.password || s.password
  if (type === 'shadowsocks') {
    const psk = typeof v.ss_psk === 'string' ? v.ss_psk.trim() : ''
    if (psk) s.ss_server_psk = psk
    else if (s.ss_server_psk && !isValidSS2022Key(v.method || s.method || '', s.ss_server_psk)) s.ss_server_psk = ''
  }

  if (type === 'vless') {
    s.flow = v.flow || ''
    s.packet_encoding = v.packet_encoding || 'xudp'
  }
  if (type === 'vmess') {
    s.vmess_security = v.vmess_security || 'auto'
    s.vmess_alter_id = v.vmess_alter_id ?? 0
  }
  if (type === 'shadowsocks') s.method = v.method
  if (HAS_BANDWIDTH.has(type)) {
    s.up_mbps = v.up_mbps || 0
    s.down_mbps = v.down_mbps || 0
    s.obfs_type = v.obfs_type === 'salamander' || v.obfs_type === 'gecko' ? v.obfs_type : ''
    s.obfs_password = s.obfs_type ? (v.obfs_password || '') : ''
    s.gecko_min_packet_size = s.obfs_type === 'gecko' ? (v.gecko_min_packet_size || 0) : 0
    s.gecko_max_packet_size = s.obfs_type === 'gecko' ? (v.gecko_max_packet_size || 0) : 0
    s.ignore_client_bandwidth = !!v.ignore_client_bandwidth
  }
  if (type === 'tuic') {
    s.congestion_control = v.congestion_control || 'cubic'
    s.auth_timeout = v.auth_timeout || '3s'
    s.zero_rtt_handshake = !!v.zero_rtt_handshake
    s.heartbeat = v.heartbeat || '10s'
    // Client relay mode: native | quic (legacy TUIC v4 values are rejected).
    delete s.tuic_udp_relay_mode
  }
  if (type === 'anytls') {
    // AnyTLS always relays UDP over the TLS stream; the flag only controls
    // whether the anytls:// share link advertises udp_over_stream=1.
    s.anytls_udp_over_stream = !!v.anytls_udp_over_stream
  }
  if (type === 'trojan') {
    const server = typeof v.trojan_fallback_server === 'string' ? v.trojan_fallback_server.trim() : ''
    if (server || v.trojan_fallback_port) {
      s.trojan_fallback = { server, server_port: v.trojan_fallback_port }
    } else {
      delete s.trojan_fallback
    }
  }
  if (type === 'snell') {
    s.snell_version = v.snell_version || 5
    s.snell_psk = v.snell_psk || ''
    // Hidden fields remain in the form when switching versions.
    s.snell_obfs_mode = s.snell_version === 5 ? (v.snell_obfs_mode || 'none') : 'none'
    s.snell_mode = s.snell_version === 6 ? (v.snell_mode || '') : ''
  }
  if (type === 'socks' || type === 'mixed' || type === 'http') {
    s.username = typeof v.username === 'string' ? v.username.trim() : ''
    s.password = typeof v.password === 'string' ? v.password : ''
  }
  // transport (vless/vmess/trojan)
  if (WS_TYPES.has(type) && EXTENDED_TRANSPORTS.has(v.transport_type)) {
    if (v.transport_type === 'ws' || v.transport_type === 'httpupgrade') {
      const headers = { ...(s.transport?.headers ?? {}) }
      const host = typeof v.ws_host === 'string' ? v.ws_host.trim() : ''
      if (host !== transportHost(headers)) {
        for (const key of Object.keys(headers)) if (key.toLowerCase() === 'host') delete headers[key]
        if (host) headers.Host = host
      }
      s.transport = {
        ...s.transport,
        type: v.transport_type,
        path: v.ws_path || '',
        headers: Object.keys(headers).length ? headers : undefined,
        max_early_data: v.max_early_data || 0,
        early_data_header: v.early_data_header || '',
      }
    } else {
      s.transport = { type: v.transport_type }
    }
  } else {
    delete s.transport
  }

  // tls
  if (NO_TLS.has(type)) {
    delete s.tls
  } else {
    const mode = v.tls_mode
    const alpn = parseALPN(v.tls_alpn) ?? (type === 'tuic' ? ['h3'] : undefined)
    if (mode === 'none' || !mode) {
      delete s.tls
    } else if (mode === 'reality') {
      const prevReality = s.tls?.reality || {}
      const reality: RealitySettings = {
        ...prevReality,
        enabled: true,
        handshake_server: v.reality_handshake_server,
        handshake_server_port: v.reality_handshake_port || 443,
        max_time_difference: String(v.reality_max_time_difference || '').trim() || undefined,
      }
      s.tls = {
        enabled: true,
        server_name: String(v.tls_server_name || '').trim() || v.reality_handshake_server,
        alpn,
        fingerprint: v.tls_fingerprint,
        reality,
      }
    } else if (mode === 'self') {
      // Keep any PEM already issued so the cert stays stable for live clients;
      // the backend generates it on first save.
      s.tls = {
        enabled: true,
        self_signed: true,
        server_name: String(v.tls_server_name || '').trim() || undefined,
        alpn,
        fingerprint: v.tls_fingerprint,
        certificate: !v.tls_cert_path && !v.tls_key_path ? s.tls?.certificate : undefined,
        key: !v.tls_cert_path && !v.tls_key_path ? s.tls?.key : undefined,
        insecure: true,
      }
    } else if (mode === 'tls') {
      const certPath = String(v.tls_cert_path || '').trim()
      const keyPath = String(v.tls_key_path || '').trim()
      s.tls = {
        enabled: true,
        server_name: String(v.tls_server_name || '').trim() || undefined,
        alpn,
        fingerprint: v.tls_fingerprint,
        certificate_path: certPath || undefined,
        key_path: keyPath || undefined,
        // Preserve imported inline PEM even though this form exposes paths.
        // Otherwise an ordinary edit turns a valid inline-TLS inbound into an
        // invalid paths-only configuration.
        certificate: !certPath && !keyPath ? s.tls?.certificate : undefined,
        key: !certPath && !keyPath ? s.tls?.key : undefined,
        insecure: v.tls_insecure !== undefined ? !!v.tls_insecure : true,
      }
    } else if (mode === 'acme') {
      const acmeDomain = String(v.acme_domain || '').trim()
      const acmeEmail = String(v.acme_email || '').trim()
      s.tls = {
        enabled: true,
        acme_domain: acmeDomain,
        acme_email: acmeEmail || undefined,
        server_name: acmeDomain,
        alpn,
        fingerprint: v.tls_fingerprint,
      }
    }
  }

  const rawSource = extraRaw ?? base.raw
  if (rawSource && Object.keys(rawSource).length > 0) {
    const mergedRaw = inboundSettingsToNativeJson(type, String(v.tag || ''), v.listen_port, { ...s, raw: rawSource })
    if (!s.tls) delete mergedRaw.tls
    else if (mergedRaw.tls && typeof mergedRaw.tls === 'object') {
      const tlsRaw = mergedRaw.tls as Record<string, unknown>
      if (!s.tls.reality?.enabled) delete tlsRaw.reality
    }
    if (!s.transport || s.transport.type === 'tcp') delete mergedRaw.transport
    s.raw = mergedRaw
  }
  return s
}

function isSubscriptionServerOnlyEdit(inbound: Inbound, values: FormVals, raw: Record<string, unknown>): boolean {
  if (values.type !== inbound.type || values.tag !== inbound.tag || values.listen_port !== inbound.listen_port) return false
  const base = inbound.settings || {}
  const originalValues = toForm(inbound)
  const original = assembleSettings(base, originalValues, inbound.type)
  const draft = assembleSettings(base, { ...values, server: originalValues.server }, inbound.type, raw)
  return JSON.stringify(original) === JSON.stringify(draft)
}

export default function InboundForm({
  serverId,
  ipv6Available = false,
  inbound,
  prefill,
  preview = false,
  onPreview,
  open,
  onClose,
  onSaved,
}: {
  serverId: number
  ipv6Available?: boolean
  inbound: Inbound | null
  prefill?: Record<string, any>
  preview?: boolean
  onPreview?: (body: Record<string, unknown>) => void
  open: boolean
  onClose: () => void
  onSaved: () => void
}) {
  const formId = useId()
  const fid = (name: string) => `${formId}-${name}`
  const [vals, setVals] = useState<FormVals>(() => prefill ?? toForm(inbound))
  const [fieldErrors, setFieldErrors] = useState<Record<string, string>>({})
  const [submitting, setSubmitting] = useState(false)
  const [editorMode, setEditorMode] = useState<'form' | 'json'>('form')
  const [rawExtra, setRawExtra] = useState<Record<string, unknown>>({})
  const [stickyTopKeys, setStickyTopKeys] = useState<Set<string>>(() => new Set())
  const [stickyTransportKeys, setStickyTransportKeys] = useState<Set<string>>(() => new Set())
  const [stickyTlsKeys, setStickyTlsKeys] = useState<Set<string>>(() => new Set())
  const [schemaJsonErrors, setSchemaJsonErrors] = useState<Record<string, string>>({})
  const [jsonText, setJsonText] = useState('')
  const [jsonError, setJsonError] = useState('')
  const schemas = useSingboxSchemas(open)
  const submitLock = useRef(false)
  const submitSessionRef = useRef(0)
  const initialJsonText = useRef('')
  const [dirty, setDirty] = useState(false)

  const setField = (key: string, value: unknown) => {
    setDirty(true)
    setVals((prev) => ({ ...prev, [key]: value }))
    setFieldErrors((prev) => {
      if (!(key in prev)) return prev
      const next = { ...prev }
      delete next[key]
      return next
    })
  }

  const patchFields = (patch: FormVals) => {
    setDirty(true)
    setVals((prev) => ({ ...prev, ...patch }))
    setFieldErrors((prev) => {
      let changed = false
      const next = { ...prev }
      for (const k of Object.keys(patch)) {
        if (k in next) {
          delete next[k]
          changed = true
        }
      }
      return changed ? next : prev
    })
  }

  const type: InboundType = (vals.type as InboundType) ?? 'shadowsocks'
  const showTLS = !NO_TLS.has(type)
  const watchedTlsMode = vals.tls_mode as string | undefined
  const tlsMode = watchedTlsMode || (showTLS ? (!inbound && type === 'vless' ? 'reality' : (TLS_REQUIRED.has(type) ? 'acme' : 'none')) : 'none')
  const transportType = vals.transport_type as string | undefined
  const snellVersion = vals.snell_version as number | undefined
  const obfsType = vals.obfs_type as string | undefined
  const method = vals.method as string | undefined
  const requestedMultiUser = !!vals.multi_user
  const multiUser = requestedMultiUser && supportsMultiUser(type, method)
  const invalidSSMultiUser = type === 'shadowsocks' && method === SS2022_CHACHA_METHOD && requestedMultiUser
  const listenMode = vals.listen_mode as string | undefined
  const listenPort = vals.listen_port as number | undefined
  const maxEarlyData = vals.max_early_data as number | undefined
  const earlyDataHeader = vals.early_data_header as string | undefined

  const variantProps = useMemo(
    () => resolveVariantProperties(schemas.inbound, type),
    [schemas.inbound, type],
  )
  const protocolExtraSchemaProps = useMemo(() => {
    const out: Record<string, JSONSchema> = {}
    for (const [k, v] of Object.entries(variantProps)) {
      if (SCHEMA_INBOUND_TOP_EXCLUDES.has(k)) continue
      if (type === 'shadowsocks' && k === 'network') continue
      if (SCHEMA_INBOUND_PRIMARY_PROTO_KEYS.has(k)) out[k] = v
    }
    return out
  }, [variantProps, type])
  const otherParamsSchemaProps = useMemo(() => {
    const candidates: Record<string, JSONSchema> = {}
    for (const [k, v] of Object.entries(variantProps)) {
      if (SCHEMA_INBOUND_TOP_EXCLUDES.has(k)) continue
      if (type !== 'shadowsocks' && SCHEMA_INBOUND_PRIMARY_PROTO_KEYS.has(k)) continue
      candidates[k] = k === 'multiplex' ? compactMultiplexSchema(v) : v
    }
    const alwaysInclude = new Set<string>(stickyTopKeys)
    if (type === 'hysteria2') alwaysInclude.add('masquerade')
    return pickPopulatedSchemaProps(candidates, rawExtra, alwaysInclude)
  }, [variantProps, type, rawExtra, stickyTopKeys])
  const transportSchemaProps = useMemo(() => {
    const trProps = variantProps.transport?.properties ?? {}
    const trRaw = (rawExtra.transport && typeof rawExtra.transport === 'object' ? rawExtra.transport : {}) as Record<string, unknown>
    if (transportType === 'grpc') {
      const candidates = {
        ...(trProps.service_name ? { service_name: trProps.service_name } : {}),
        ...(trProps.idle_timeout ? { idle_timeout: trProps.idle_timeout } : {}),
        ...(trProps.ping_timeout ? { ping_timeout: trProps.ping_timeout } : {}),
        ...(trProps.permit_without_stream ? { permit_without_stream: trProps.permit_without_stream } : {}),
      }
      return pickPopulatedSchemaProps(candidates, trRaw, new Set(['service_name', ...stickyTransportKeys]))
    }
    if (transportType === 'http') {
      const candidates = {
        ...(trProps.host ? { host: trProps.host } : {}),
        ...(trProps.path ? { path: trProps.path } : {}),
        ...(trProps.method ? { method: trProps.method } : {}),
        ...(trProps.headers ? { headers: trProps.headers } : {}),
        ...(trProps.idle_timeout ? { idle_timeout: trProps.idle_timeout } : {}),
        ...(trProps.ping_timeout ? { ping_timeout: trProps.ping_timeout } : {}),
      }
      return pickPopulatedSchemaProps(candidates, trRaw, new Set(['host', 'path', ...stickyTransportKeys]))
    }
    return {}
  }, [variantProps, transportType, rawExtra.transport, stickyTransportKeys])
  const tlsAdvSchemaProps = useMemo(() => {
    const tlsProps = variantProps.tls?.properties ?? {}
    const candidates: Record<string, JSONSchema> = {}
    for (const [k, v] of Object.entries(tlsProps)) {
      if (!SCHEMA_TLS_STANDARD_KEYS.has(k)) candidates[k] = v
    }
    return pickPopulatedSchemaProps(candidates, (rawExtra.tls && typeof rawExtra.tls === 'object' ? rawExtra.tls : {}) as Record<string, unknown>, stickyTlsKeys)
  }, [variantProps, rawExtra.tls, stickyTlsKeys])

  const seedStickyFromRaw = (targetType: InboundType, raw: Record<string, unknown>) => {
    const props = resolveVariantProperties(schemas.inbound, targetType)
    const topCandidates: Record<string, JSONSchema> = {}
    for (const [k, schema] of Object.entries(props)) {
      if (SCHEMA_INBOUND_TOP_EXCLUDES.has(k)) continue
      if (targetType !== 'shadowsocks' && SCHEMA_INBOUND_PRIMARY_PROTO_KEYS.has(k)) continue
      topCandidates[k] = k === 'multiplex' ? compactMultiplexSchema(schema) : schema
    }
    setStickyTopKeys(new Set(Object.keys(pickPopulatedSchemaProps(topCandidates, raw))))
    const trRaw = (raw.transport && typeof raw.transport === 'object' ? raw.transport : {}) as Record<string, unknown>
    setStickyTransportKeys(new Set(Object.keys(pickPopulatedSchemaProps((props.transport?.properties ?? {}), trRaw))))
    const tlsRaw = (raw.tls && typeof raw.tls === 'object' ? raw.tls : {}) as Record<string, unknown>
    const tlsCandidates: Record<string, JSONSchema> = {}
    for (const [k, schema] of Object.entries(props.tls?.properties ?? {})) {
      if (!SCHEMA_TLS_STANDARD_KEYS.has(k)) tlsCandidates[k] = schema
    }
    setStickyTlsKeys(new Set(Object.keys(pickPopulatedSchemaProps(tlsCandidates, tlsRaw))))
  }
  const updateRawExtra = (updater: Record<string, unknown> | ((prev: Record<string, unknown>) => Record<string, unknown>)) => {
    setDirty(true)
    setRawExtra((prev) => {
      const next = typeof updater === 'function' ? updater(prev) : updater
      const changed = Object.keys(next).filter((k) => next[k] !== prev[k])
      if (changed.length > 0) {
        setStickyTopKeys((s) => {
          if (changed.every((k) => s.has(k))) return s
          const copy = new Set(s)
          for (const k of changed) copy.add(k)
          return copy
        })
      }
      return next
    })
  }
  const updateRawTransport = (nextTr: Record<string, unknown>) => {
    setDirty(true)
    setRawExtra((prev) => {
      const prevTr = (prev.transport && typeof prev.transport === 'object' ? prev.transport : {}) as Record<string, unknown>
      const changed = Object.keys(nextTr).filter((k) => nextTr[k] !== prevTr[k])
      if (changed.length > 0) {
        setStickyTransportKeys((s) => {
          if (changed.every((k) => s.has(k))) return s
          const copy = new Set(s)
          for (const k of changed) copy.add(k)
          return copy
        })
      }
      return { ...prev, transport: nextTr }
    })
  }
  const updateRawTls = (nextTls: Record<string, unknown>) => {
    setDirty(true)
    setRawExtra((prev) => {
      const prevTls = (prev.tls && typeof prev.tls === 'object' ? prev.tls : {}) as Record<string, unknown>
      const changed = Object.keys(nextTls).filter((k) => nextTls[k] !== prevTls[k])
      if (changed.length > 0) {
        setStickyTlsKeys((s) => {
          if (changed.every((k) => s.has(k))) return s
          const copy = new Set(s)
          for (const k of changed) copy.add(k)
          return copy
        })
      }
      return { ...prev, tls: nextTls }
    })
  }

  useLayoutEffect(() => {
    submitSessionRef.current += 1
    submitLock.current = false
    setSubmitting(false)
    return () => { submitSessionRef.current += 1 }
  }, [open, serverId, inbound?.id])

  useEffect(() => {
    if (!open) return
    const initialVals = prefill ?? toForm(inbound)
    setVals(initialVals)
    setFieldErrors({})
    const initialRaw = cloneJson((inbound?.settings?.raw ?? {}) as Record<string, unknown>)
    setRawExtra(initialRaw)
    seedStickyFromRaw((initialVals.type ?? inbound?.type ?? 'shadowsocks') as InboundType, initialRaw)
    setSchemaJsonErrors({})
    setEditorMode('form')
    setJsonError('')
    setDirty(false)
    setJsonText(
      inbound
        ? JSON.stringify(inboundSettingsToNativeJson(inbound.type, inbound.tag, inbound.listen_port, inbound.settings || {}), null, 2)
        : '',
    )
  }, [open, inbound, prefill])

  useEffect(() => {
    if (!open || !showTLS) return
    if (!vals.tls_mode) {
      setVals((prev) => prev.tls_mode ? prev : {
        ...prev,
        tls_mode: !inbound && type === 'vless' ? 'reality' : (TLS_REQUIRED.has(type) ? 'acme' : 'none'),
      })
    }
  }, [open, showTLS, type, inbound, vals.tls_mode])

  const switchEditorMode = (nextMode: string) => {
    if (nextMode !== 'form' && nextMode !== 'json') return
    if (nextMode === editorMode) return
    setJsonError('')
    if (nextMode === 'json') {
      const v = vals
      const activeType = (v.type || type) as InboundType
      const settings = assembleSettings(inbound?.settings || {}, v, activeType, rawExtra)
      const nativeObj = inboundSettingsToNativeJson(activeType, String(v.tag || ''), Number(v.listen_port || 0) || undefined, settings)
      initialJsonText.current = JSON.stringify(nativeObj, null, 2)
      setJsonText(initialJsonText.current)
      setEditorMode('json')
      return
    }
    if (jsonText === initialJsonText.current) {
      setEditorMode('form')
      return
    }
    try {
      const parsed = JSON.parse(jsonText || '{}') as Record<string, unknown>
      if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
        setJsonError('配置必须是 JSON 对象')
        return
      }
      const schemaErr = validateObjectBySchema(schemas.inbound, parsed)
      if (schemaErr) {
        setJsonError(schemaErr)
        return
      }
      const nextType = (typeof parsed.type === 'string' && TYPES.some((t) => t.value === parsed.type) ? parsed.type : type) as InboundType
      if (inbound && nextType !== inbound.type) {
        setJsonError(`编辑已有入站时不能修改协议类型（当前为 ${inbound.type}）`)
        return
      }
      const prevFormVals = vals
      const activeMethod = typeof parsed.method === 'string' ? parsed.method : prevFormVals.method
      const isMultiUser = !!(prevFormVals.multi_user ?? inbound?.settings?.multi_user) && supportsMultiUser(nextType, activeMethod)
      if (!isMultiUser && Array.isArray(parsed.users) && parsed.users.length > 1) {
        setJsonError('当前处于单用户模式，不支持在 JSON 中配置多个 users；请开启“单端口多用户”或仅保留 1 条用户凭证')
        return
      }
      const prevSettings = assembleSettings(inbound?.settings || {}, prevFormVals, nextType, rawExtra)
      const nextSettings = nativeJsonToInboundSettings(prevSettings, parsed)
      const nextTag = typeof parsed.tag === 'string' ? parsed.tag : ''
      const nextPort = typeof parsed.listen_port === 'number' ? parsed.listen_port : (vals.listen_port || 0)
      const nextRaw = cloneJson(nextSettings.raw ?? {})
      setRawExtra(nextRaw)
      seedStickyFromRaw(nextType, nextRaw)
      setSchemaJsonErrors({})
      setFieldErrors({})
      setVals(
        toForm({
          ...(inbound ?? { id: 0, server_id: serverId, enabled: true, remark: '', created_at: '', updated_at: '' }),
          type: nextType,
          tag: nextTag,
          listen_port: nextPort,
          settings: nextSettings,
        }),
      )
      setEditorMode('form')
    } catch (err) {
      setJsonError(err instanceof Error ? `JSON 解析失败: ${err.message}` : 'JSON 格式错误')
    }
  }

  const tlsModeOptions = (t: InboundType = type) => {
    const opts: { value: string; label: string }[] = []
    if (!TLS_REQUIRED.has(t)) opts.push({ value: 'none', label: '无 TLS' })
    if (REALITY_TYPES.has(t)) opts.push({ value: 'reality', label: 'REALITY' })
    opts.push({ value: 'acme', label: 'ACME 自动证书' })
    opts.push({ value: 'tls', label: '证书文件' })
    if (inbound?.settings?.tls?.self_signed) opts.push({ value: 'self', label: '自签证书（旧）' })
    return opts
  }

  const showTransport = WS_TYPES.has(type)
  const canMultiUser = supportsMultiUser(type, method)
  const hasProtocolSchemaExtras = Object.keys(protocolExtraSchemaProps).length > 0
  const hasInlineCert = !!(inbound?.settings?.tls?.certificate && inbound?.settings?.tls?.key)
  const showTLSFingerprint = showTLS && tlsMode !== 'none' && type !== 'hysteria2' && type !== 'tuic' && type !== 'http'

  const validateForm = (v: FormVals): Record<string, string> => {
    const errs: Record<string, string> = {}
    const t = (v.type as InboundType) ?? 'shadowsocks'
    if (!t) errs.type = '请选择协议'
    if (t !== 'tun' && v.listen_mode === 'ipv6' && !ipv6Available) {
      errs.listen_mode = '服务器当前没有可用的 IPv6 地址，请选择其他监听方式'
    }
    if (t === 'shadowsocks') {
      if (!v.method) errs.method = '请选择加密方式'
      const raw = String(v.ss_psk || '').trim()
      const m = String(v.method || '')
      const required = ss2022KeyLen(m)
      if (raw && required > 0 && !isValidSS2022Key(m, raw)) {
        errs.ss_psk = `此加密方式需要 ${required} 字节的 Base64 密钥，可留空自动生成或点击“随机”`
      }
    }
    if (v.multi_user && !supportsMultiUser(t, v.method)) {
      errs.multi_user = SS_MULTI_USER_ERROR
    }
    const isMulti = !!v.multi_user && supportsMultiUser(t, v.method)
    if ((t === 'socks' || t === 'mixed' || t === 'http') && !isMulti) {
      if (v.password && !String(v.username || '').trim()) errs.username = '填写密码时必须同时填写用户名'
      if (String(v.username || '').trim() && !v.password) errs.password = '填写用户名时必须同时填写密码'
    }
    if (HAS_BANDWIDTH.has(t) && v.obfs_type === 'gecko' && !v.obfs_password) {
      errs.obfs_password = '请填写 gecko 混淆密码'
    }
    if (t === 'tuic') {
      if (!v.congestion_control) errs.congestion_control = '请选择拥塞控制'
      if (!v.auth_timeout) errs.auth_timeout = '请填写认证超时'
      else {
        const err = validateDuration(v.auth_timeout, false)
        if (err) errs.auth_timeout = err
      }
      if (!v.heartbeat) errs.heartbeat = '请填写心跳间隔'
      else {
        const err = validateDuration(v.heartbeat, false)
        if (err) errs.heartbeat = err
      }
    }
    if (t === 'trojan') {
      if (v.trojan_fallback_port && !String(v.trojan_fallback_server || '').trim()) {
        errs.trojan_fallback_server = '填写回落端口时必须同时填写回落服务器'
      }
      if (String(v.trojan_fallback_server || '').trim() && !v.trojan_fallback_port) {
        errs.trojan_fallback_port = '填写回落服务器时必须同时填写回落端口'
      }
    }
    if (!NO_TLS.has(t)) {
      const mode = v.tls_mode || (!inbound && t === 'vless' ? 'reality' : (TLS_REQUIRED.has(t) ? 'acme' : 'none'))
      if (!mode) errs.tls_mode = '请选择 TLS 模式'
      if (mode === 'reality') {
        if (!String(v.reality_handshake_server || '').trim()) {
          errs.reality_handshake_server = '请填写伪装目标域名'
        }
        const err = validateDuration(v.reality_max_time_difference, true)
        if (err) errs.reality_max_time_difference = err
      } else if (mode === 'acme') {
        if (!String(v.acme_domain || '').trim()) {
          errs.acme_domain = '请填写 ACME 域名'
        }
      } else if (mode === 'tls' && !hasInlineCert) {
        if (!String(v.tls_cert_path || '').trim()) errs.tls_cert_path = '请填写证书路径'
        if (!String(v.tls_key_path || '').trim()) errs.tls_key_path = '请填写私钥路径'
      }
    }
    return errs
  }

  const handleSchemaJsonError = (fieldKey: string, err: string | null) => {
    setJsonError('')
    setSchemaJsonErrors((prev) => {
      if (!err) {
        if (!(fieldKey in prev)) return prev
        const next = { ...prev }
        delete next[fieldKey]
        return next
      }
      if (prev[fieldKey] === err) return prev
      return { ...prev, [fieldKey]: err }
    })
  }

  const submit = async () => {
    if (!open || submitLock.current) return
    submitLock.current = true
    const session = submitSessionRef.current
    setSubmitting(true)
    try {
      const values = vals
      const subscriptionServer = String(values.server ?? '')
      if (
        inbound && !preview && !prefill && subscriptionServer !== (inbound.settings?.server ?? '') &&
        (editorMode === 'form' || jsonText === initialJsonText.current) && !Object.keys(schemaJsonErrors).length &&
        isSubscriptionServerOnlyEdit(inbound, values, rawExtra)
      ) {
        const saved = await applyWithToast(`inbound-${inbound.id}`, () =>
          updateInbound(serverId, inbound.id, { settings: { server: subscriptionServer.trim() } }), '正在保存')
        if (saved && session === submitSessionRef.current) {
          onClose()
          onSaved()
        }
        return
      }
      let body: {
        type: InboundType
        tag: string
        listen_port: number
        settings: InboundSettings
      }
      if (editorMode === 'json') {
        setJsonError('')
        let parsed: Record<string, unknown>
        try {
          parsed = JSON.parse(jsonText || '{}') as Record<string, unknown>
        } catch (err) {
          setJsonError(err instanceof Error ? `JSON 解析失败: ${err.message}` : 'JSON 格式错误')
          return
        }
        if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
          setJsonError('配置必须是 JSON 对象')
          return
        }
        const schemaErr = validateObjectBySchema(schemas.inbound, parsed)
        if (schemaErr) {
          setJsonError(schemaErr)
          return
        }
        const nextType = (typeof parsed.type === 'string' && TYPES.some((t) => t.value === parsed.type) ? parsed.type : type) as InboundType
        if (inbound && nextType !== inbound.type) {
          setJsonError(`编辑已有入站时不能修改协议类型（当前为 ${inbound.type}）`)
          return
        }
        const prevFormVals = vals
        const activeMethod = typeof parsed.method === 'string' ? parsed.method : prevFormVals.method
        const isMultiUser = !!(prevFormVals.multi_user ?? inbound?.settings?.multi_user) && supportsMultiUser(nextType, activeMethod)
        if (!isMultiUser && Array.isArray(parsed.users) && parsed.users.length > 1) {
          setJsonError('当前处于单用户模式，不支持在 JSON 中配置多个 users；请开启“单端口多用户”或仅保留 1 条用户凭证')
          return
        }
        const prevSettings = assembleSettings(inbound?.settings || {}, prevFormVals, nextType, rawExtra)
        const nextSettings = nativeJsonToInboundSettings(prevSettings, parsed)
        body = {
          type: nextType,
          tag: typeof parsed.tag === 'string' ? parsed.tag : '',
          listen_port: nextType === 'tun' ? Number(parsed.listen_port || 0) : (Number(parsed.listen_port || 0) || randomPort()),
          settings: nextSettings,
        }
      } else {
        setJsonError('')
        const errs = validateForm(vals)
        setFieldErrors(errs)
        const firstErrKey = Object.keys(errs)[0]
        if (firstErrKey) {
          document.querySelectorAll<HTMLDetailsElement>('details.fm-group').forEach((group) => { group.open = true })
          document.getElementById(fid(firstErrKey))?.scrollIntoView({ block: 'center', behavior: 'smooth' })
          return
        }
        if (session !== submitSessionRef.current) return
        const badJson = Object.values(schemaJsonErrors)[0]
        if (badJson) {
          setJsonError(badJson)
          return
        }
        const v: FormVals = { ...vals, tls_mode: showTLS ? tlsMode : vals.tls_mode }
        const settings = assembleSettings(inbound?.settings || {}, v, v.type, rawExtra)
        const nextListenPort: number = v.type === 'tun' ? Number(v.listen_port || 0) : (v.listen_port || randomPort())
        if (v.type !== 'tun' && !v.listen_port && nextListenPort > 0) {
          setField('listen_port', nextListenPort)
        }
        const nativeObj = inboundSettingsToNativeJson(v.type as InboundType, String(v.tag || ''), v.type === 'tun' ? 0 : nextListenPort, settings)
        const schemaErr = validateObjectBySchema(schemas.inbound, nativeObj)
        if (schemaErr) {
          setJsonError(schemaErr)
          return
        }
        body = {
          type: v.type as InboundType,
          tag: v.tag,
          listen_port: nextListenPort,
          settings,
        }
      }
      if (preview) {
        onPreview?.({ ...body, enabled: inbound?.enabled ?? true })
        return
      }
      const editing = inbound
      if (editing && (body.settings.server ?? '') === (editing.settings?.server ?? '')) {
        delete body.settings.server
      }
      const saved = await applyWithToast(`inbound-${editing ? editing.id : 'new'}`, () =>
        editing ? updateInbound(serverId, editing.id, body) : createInbound(serverId, { ...body, enabled: true }),
        '正在保存',
      )
      if (!saved || session !== submitSessionRef.current) return
      onClose()
      onSaved()
    } finally {
      if (session === submitSessionRef.current) {
        submitLock.current = false
        setSubmitting(false)
      }
    }
  }

  const handleTypeChange = (t: InboundType) => {
    setRawExtra({})
    setStickyTopKeys(new Set())
    setStickyTransportKeys(new Set())
    setStickyTlsKeys(new Set())
    setSchemaJsonErrors({})
    setJsonError('')
    setFieldErrors({})
    const allowed = tlsModeOptions(t).map((o) => o.value)
    const patch: FormVals = { type: t }
    const currentTls = vals.tls_mode
    if (!currentTls || !allowed.includes(currentTls) || (!inbound && t === 'vless' && currentTls === 'none')) {
      patch.tls_mode = t === 'vless' && allowed.includes('reality') ? 'reality' : allowed[0]
    }
    const currentAlpn = String(vals.tls_alpn ?? '').trim()
    if (t === 'tuic' && !currentAlpn) {
      patch.tls_alpn = 'h3'
    } else if (t !== 'tuic' && type === 'tuic' && currentAlpn === 'h3') {
      patch.tls_alpn = undefined
    }
    const defaults: FormVals = {
      listen_port: randomPort(),
      flow: 'xtls-rprx-vision',
      method: '2022-blake3-aes-128-gcm',
      vmess_security: 'auto',
      vmess_alter_id: 0,
      congestion_control: 'cubic',
      auth_timeout: '3s',
      heartbeat: '10s',
      transport_type: 'tcp',
      snell_version: 6,
      snell_obfs_mode: 'none',
      snell_mode: '',
      multi_user: false,
    }
    for (const [k, defVal] of Object.entries(defaults)) {
      if (vals[k] === undefined) patch[k] = defVal
    }
    patchFields(patch)
  }

  return (
    <Dialog open={open} onOpenChange={(next) => { if (!next && !submitting) onClose() }}>
      <DialogContent
        className="ui-modal fm-modal inbound-compact flex max-h-[88dvh] flex-col gap-0 p-0 sm:max-w-[680px]"
        showCloseButton={!submitting}
        aria-describedby={undefined}
        onEscapeKeyDown={(e) => { if (submitting) e.preventDefault() }}
        onPointerDownOutside={(e) => { if (submitting || dirty) e.preventDefault() }}
      >
        <header className="ui-modal-header">
          <DialogTitle className="ui-modal-title">
            <span className="inbound-compact-heading">{!preview && inbound ? '编辑入站' : '新增入站'}</span>
          </DialogTitle>
        </header>
        <div className="ui-modal-body overflow-y-auto">
          <fieldset disabled={submitting} aria-busy={submitting} className="inbound-compact-fieldset">
            <div className="mb-3 flex items-center justify-between gap-3">
              <EditorModeToggle
                ariaLabel="入站编辑模式"
                value={editorMode}
                onChange={switchEditorMode}
                disabled={submitting}
              />
            </div>
            {editorMode === 'json' ? (
              <div className="space-y-3">
                {jsonError && <Alert variant="destructive">{jsonError}</Alert>}
                <JsonCodeEditor
                  ariaLabel="inbound.json"
                  value={jsonText}
                  disabled={submitting}
                  onChange={(val) => {
                    setJsonText(val)
                    setDirty(true)
                    if (jsonError) setJsonError('')
                  }}
                />
              </div>
            ) : (
              <form
                className="fm-form inbound-compact-form"
                onSubmit={(e) => { e.preventDefault(); void submit() }}
              >
                {jsonError && <Alert variant="destructive" className="mb-3">{jsonError}</Alert>}
                <div className="fm-grid" data-panel="inbound">
                  <FormFieldItem id={fid('type')} label="协议" required error={fieldErrors.type} className="inbound-compact-type">
                    <FormSelect
                      id={fid('type')}
                      value={type}
                      options={TYPES}
                      disabled={!!inbound}
                      onChange={(t) => { if (t) handleTypeChange(t) }}
                    />
                  </FormFieldItem>
                  {type !== 'tun' && (
                    <>
                      <FormFieldItem id={fid('listen_mode')} label="监听" error={fieldErrors.listen_mode}>
                        <FormSelect
                          id={fid('listen_mode')}
                          value={listenMode === 'ipv6' && !ipv6Available ? undefined : listenMode}
                          placeholder={listenMode === 'ipv6' ? 'IPv6 不可用' : undefined}
                          options={[
                            { value: 'all', label: '双栈' },
                            { value: 'local', label: '本机' },
                            { value: 'ipv4', label: 'IPv4' },
                            ...(ipv6Available ? [{ value: 'ipv6', label: 'IPv6' }] : []),
                          ]}
                          onChange={(v) => setField('listen_mode', v ?? 'all')}
                        />
                      </FormFieldItem>
                      <TooltipProvider delayDuration={180}>
                        <FormFieldItem
                          id={fid('client_port')}
                          label={(
                            <span className="inbound-label-hint">
                              连接端口
                              <Tooltip>
                                <TooltipTrigger asChild>
                                  <Info className="inbound-hint-icon" aria-hidden="true" />
                                </TooltipTrigger>
                                <TooltipContent>客户端订阅与节点链接使用的端口，留空则与监听端口一致</TooltipContent>
                              </Tooltip>
                            </span>
                          )}
                        >
                          <NumberInput
                            id={fid('client_port')}
                            precision={0}
                            min={1}
                            max={65535}
                            placeholder={listenPort ? String(listenPort) : '同监听端口'}
                            className="mono"
                            value={vals.client_port}
                            onChange={(v) => setField('client_port', v)}
                          />
                        </FormFieldItem>
                        <FormFieldItem
                          id={fid('listen_port')}
                          label={(
                            <span className="inbound-label-hint">
                              监听端口
                              <Tooltip>
                                <TooltipTrigger asChild>
                                  <Info className="inbound-hint-icon" aria-hidden="true" />
                                </TooltipTrigger>
                                <TooltipContent>服务端 sing-box 实际监听运行的端口</TooltipContent>
                              </Tooltip>
                            </span>
                          )}
                        >
                          <NumberInput
                            id={fid('listen_port')}
                            precision={0}
                            min={1}
                            max={65535}
                            className="mono"
                            value={vals.listen_port}
                            onChange={(v) => setField('listen_port', v)}
                          />
                        </FormFieldItem>
                        <FormFieldItem
                          id={fid('server')}
                          label={(
                            <span className="inbound-label-hint">
                              连接地址
                              <Tooltip>
                                <TooltipTrigger asChild>
                                  <Info className="inbound-hint-icon" aria-hidden="true" />
                                </TooltipTrigger>
                                <TooltipContent>客户端订阅与节点链接使用的域名或 IP，留空则使用服务器默认地址</TooltipContent>
                              </Tooltip>
                            </span>
                          )}
                        >
                          <ClearableInput
                            id={fid('server')}
                            spellCheck={false}
                            className="mono"
                            value={vals.server}
                            onChange={(v) => setField('server', v)}
                          />
                        </FormFieldItem>
                      </TooltipProvider>
                    </>
                  )}
                  <FormFieldItem id={fid('tag')} label="标签">
                    <Input
                      id={fid('tag')}
                      className="ui-input h-9"
                      value={vals.tag ?? ''}
                      onChange={(e) => setField('tag', e.target.value)}
                    />
                  </FormFieldItem>
                  {type === 'shadowsocks' && (
                    <FormFieldItem
                      id={fid('method')}
                      label="加密方式"
                      required
                      error={fieldErrors.method}
                      className="fm-full"
                      extra={method === SS2022_CHACHA_METHOD ? (
                        invalidSSMultiUser
                          ? <span className="fm-warn">当前多用户配置无效：{SS_MULTI_USER_ERROR}</span>
                          : '仅支持单用户共享密码，切换到此加密方式会关闭多用户'
                      ) : undefined}
                    >
                      <FormSelect
                        id={fid('method')}
                        value={vals.method}
                        options={SHADOWSOCKS_METHODS.map((m) => ({ value: m, label: m }))}
                        onChange={(value) => {
                          if (!value) return
                          const patch: FormVals = { method: value }
                          if (value !== method && !supportsMultiUser('shadowsocks', value)) {
                            patch.multi_user = false
                          }
                          const required = ss2022KeyLen(value)
                          const currentPsk = String(vals.ss_psk || '').trim()
                          if (required > 0 && currentPsk && !isValidSS2022Key(value, currentPsk)) {
                            patch.ss_psk = randomBase64(required)
                          }
                          patchFields(patch)
                        }}
                      />
                    </FormFieldItem>
                  )}
                  {(canMultiUser || invalidSSMultiUser) && (
                    <div className="fm-switches">
                      <SwitchFieldRow
                        id={fid('multi_user')}
                        label="单端口多用户"
                        checked={!!vals.multi_user}
                        error={fieldErrors.multi_user}
                        onCheckedChange={(checked) => setField('multi_user', checked)}
                      />
                      {multiUser && inbound && !inbound.settings?.multi_user && (
                        <div className="fm-warn">将更换该入站凭证，已分享的订阅需重新更新</div>
                      )}
                    </div>
                  )}

                  {!multiUser && UUID_TYPES.has(type) && (
                    <FormFieldItem id={fid('uuid')} label="UUID" className="fm-full">
                      <div className="flex items-center gap-1.5">
                        <Input
                          id={fid('uuid')}
                          className="ui-input mono h-9 flex-1"
                          placeholder={inbound ? '留空保持当前凭据' : '留空自动生成'}
                          value={vals.uuid ?? ''}
                          onChange={(e) => setField('uuid', e.target.value)}
                        />
                        <Button type="button" variant="outline" className="h-9 shrink-0 px-3 text-[13px]" onClick={() => setField('uuid', randomUUID())}>
                          随机
                        </Button>
                      </div>
                    </FormFieldItem>
                  )}
                  {!multiUser && PW_TYPES.has(type) && (
                    <FormFieldItem id={fid('password')} label="密码" className="fm-full">
                      <div className="flex items-center gap-1.5">
                        <Input
                          id={fid('password')}
                          className="ui-input mono h-9 flex-1"
                          placeholder={inbound ? '留空保持当前凭据' : '留空自动生成'}
                          value={vals.password ?? ''}
                          onChange={(e) => setField('password', e.target.value)}
                        />
                        <Button type="button" variant="outline" className="h-9 shrink-0 px-3 text-[13px]" onClick={() => setField('password', randomHex(16))}>
                          随机
                        </Button>
                      </div>
                    </FormFieldItem>
                  )}
                  {type === 'shadowsocks' && (
                    <FormFieldItem id={fid('ss_psk')} label="密码 / PSK" error={fieldErrors.ss_psk} className="fm-full">
                      <div className="flex items-center gap-1.5">
                        <Input
                          id={fid('ss_psk')}
                          className="ui-input mono h-9 flex-1"
                          placeholder={inbound ? '留空保持当前凭据' : '留空自动生成'}
                          value={vals.ss_psk ?? ''}
                          onChange={(e) => setField('ss_psk', e.target.value)}
                        />
                        <Button
                          type="button"
                          variant="outline"
                          className="h-9 shrink-0 px-3 text-[13px]"
                          onClick={() => setField('ss_psk', randomBase64(ss2022KeyLen(vals.method) || 16))}
                        >
                          随机
                        </Button>
                      </div>
                    </FormFieldItem>
                  )}
                  {type === 'snell' && (
                    <FormFieldItem id={fid('snell_psk')} label="PSK" className="fm-full">
                      <div className="flex items-center gap-1.5">
                        <Input
                          id={fid('snell_psk')}
                          className="ui-input mono h-9 flex-1"
                          placeholder={inbound ? '留空保持当前凭据' : '留空自动生成'}
                          value={vals.snell_psk ?? ''}
                          onChange={(e) => setField('snell_psk', e.target.value)}
                        />
                        <Button type="button" variant="outline" className="h-9 shrink-0 px-3 text-[13px]" onClick={() => setField('snell_psk', randomHex(16))}>
                          生成
                        </Button>
                      </div>
                    </FormFieldItem>
                  )}
                  {(type === 'socks' || type === 'mixed' || type === 'http') && !multiUser && (
                    <>
                      <FormFieldItem id={fid('username')} label="用户名" error={fieldErrors.username}>
                        <Input
                          id={fid('username')}
                          autoComplete="off"
                          className="ui-input h-9"
                          value={vals.username ?? ''}
                          onChange={(e) => setField('username', e.target.value)}
                        />
                      </FormFieldItem>
                      <FormFieldItem id={fid('password')} label="密码" error={fieldErrors.password}>
                        <PasswordInput
                          id={fid('password')}
                          autoComplete="new-password"
                          value={vals.password}
                          onChange={(v) => setField('password', v)}
                        />
                      </FormFieldItem>
                    </>
                  )}

                  {type === 'vless' && (
                    <FormFieldItem id={fid('flow')} label="Flow" className="fm-full">
                      <FormSelect
                        id={fid('flow')}
                        value={vals.flow ?? ''}
                        options={[
                          { value: '', label: '无' },
                          { value: 'xtls-rprx-vision', label: 'xtls-rprx-vision' },
                        ]}
                        onChange={(v) => setField('flow', v ?? '')}
                      />
                    </FormFieldItem>
                  )}
                  {type === 'vmess' && (
                    <>
                      <FormFieldItem id={fid('vmess_security')} label="客户端加密方式">
                        <FormSelect
                          id={fid('vmess_security')}
                          value={vals.vmess_security ?? 'auto'}
                          options={VMESS_SECURITIES.map((value) => ({ value, label: value }))}
                          onChange={(v) => setField('vmess_security', v ?? 'auto')}
                        />
                      </FormFieldItem>
                      <FormFieldItem id={fid('vmess_alter_id')} label="Alter ID">
                        <NumberInput
                          id={fid('vmess_alter_id')}
                          min={0}
                          precision={0}
                          value={vals.vmess_alter_id}
                          onChange={(v) => setField('vmess_alter_id', v)}
                        />
                      </FormFieldItem>
                    </>
                  )}
                  {HAS_BANDWIDTH.has(type) && (
                    <>
                      <FormFieldItem id={fid('up_mbps')} label="上行 Mbps">
                        <NumberInput
                          id={fid('up_mbps')}
                          precision={0}
                          min={0}
                          value={vals.up_mbps}
                          onChange={(v) => setField('up_mbps', v)}
                        />
                      </FormFieldItem>
                      <FormFieldItem id={fid('down_mbps')} label="下行 Mbps">
                        <NumberInput
                          id={fid('down_mbps')}
                          precision={0}
                          min={0}
                          value={vals.down_mbps}
                          onChange={(v) => setField('down_mbps', v)}
                        />
                      </FormFieldItem>
                      <FormFieldItem id={fid('obfs_type')} label="混淆类型" className={obfsType ? undefined : 'fm-full'}>
                        <FormSelect
                          id={fid('obfs_type')}
                          value={vals.obfs_type ?? ''}
                          options={[
                            { value: '', label: '无' },
                            { value: 'salamander', label: 'salamander' },
                            { value: 'gecko', label: 'gecko' },
                          ]}
                          onChange={(v) => setField('obfs_type', v ?? '')}
                        />
                      </FormFieldItem>
                      {obfsType === 'salamander' && (
                        <FormFieldItem id={fid('obfs_password')} label="混淆密码">
                          <PasswordInput
                            id={fid('obfs_password')}
                            value={vals.obfs_password}
                            onChange={(v) => setField('obfs_password', v)}
                          />
                        </FormFieldItem>
                      )}
                      {obfsType === 'gecko' && (
                        <>
                          <FormFieldItem id={fid('obfs_password')} label="混淆密码" required error={fieldErrors.obfs_password}>
                            <PasswordInput
                              id={fid('obfs_password')}
                              value={vals.obfs_password}
                              onChange={(v) => setField('obfs_password', v)}
                            />
                          </FormFieldItem>
                          <FormFieldItem id={fid('gecko_min_packet_size')} label="最小包大小">
                            <NumberInput
                              id={fid('gecko_min_packet_size')}
                              min={512}
                              precision={0}
                              value={vals.gecko_min_packet_size}
                              onChange={(v) => setField('gecko_min_packet_size', v)}
                            />
                          </FormFieldItem>
                          <FormFieldItem id={fid('gecko_max_packet_size')} label="最大包大小">
                            <NumberInput
                              id={fid('gecko_max_packet_size')}
                              min={512}
                              precision={0}
                              value={vals.gecko_max_packet_size}
                              onChange={(v) => setField('gecko_max_packet_size', v)}
                            />
                          </FormFieldItem>
                        </>
                      )}
                    </>
                  )}
                  {type === 'tuic' && (
                    <>
                      <FormFieldItem id={fid('congestion_control')} label="拥塞控制" required error={fieldErrors.congestion_control} className="fm-full">
                        <FormSelect
                          id={fid('congestion_control')}
                          value={vals.congestion_control ?? 'cubic'}
                          options={['cubic', 'new_reno', 'bbr'].map((v) => ({ value: v, label: v }))}
                          onChange={(v) => setField('congestion_control', v ?? 'cubic')}
                        />
                      </FormFieldItem>
                      <FormFieldItem id={fid('auth_timeout')} label="认证超时" required error={fieldErrors.auth_timeout}>
                        <Input
                          id={fid('auth_timeout')}
                          className="ui-input mono h-9"
                          value={vals.auth_timeout ?? ''}
                          onChange={(e) => setField('auth_timeout', e.target.value)}
                        />
                      </FormFieldItem>
                      <FormFieldItem id={fid('heartbeat')} label="心跳间隔" required error={fieldErrors.heartbeat}>
                        <Input
                          id={fid('heartbeat')}
                          className="ui-input mono h-9"
                          value={vals.heartbeat ?? ''}
                          onChange={(e) => setField('heartbeat', e.target.value)}
                        />
                      </FormFieldItem>
                    </>
                  )}
                  {type === 'snell' && (
                    <>
                      <FormFieldItem id={fid('snell_version')} label="版本">
                        <FormSelect<number>
                          id={fid('snell_version')}
                          value={vals.snell_version ?? 5}
                          options={[{ value: 5, label: 'v5' }, { value: 6, label: 'v6' }]}
                          onChange={(v) => setField('snell_version', v ?? 5)}
                        />
                      </FormFieldItem>
                      {snellVersion === 6 ? (
                        <FormFieldItem id={fid('snell_mode')} label="模式">
                          <FormSelect
                            id={fid('snell_mode')}
                            allowClear
                            value={vals.snell_mode ?? ''}
                            options={[
                              { value: '', label: '默认' },
                              { value: 'unshaped', label: 'unshaped' },
                              { value: 'unsafe-raw', label: 'unsafe-raw' },
                            ]}
                            onChange={(v) => setField('snell_mode', v ?? '')}
                          />
                        </FormFieldItem>
                      ) : (
                        <FormFieldItem id={fid('snell_obfs_mode')} label="混淆">
                          <FormSelect
                            id={fid('snell_obfs_mode')}
                            value={vals.snell_obfs_mode ?? 'none'}
                            options={[{ value: 'none', label: '无' }, { value: 'http', label: 'http' }, { value: 'tls', label: 'tls' }]}
                            onChange={(v) => setField('snell_obfs_mode', v ?? 'none')}
                          />
                        </FormFieldItem>
                      )}
                    </>
                  )}
                  {(type === 'tuic' || HAS_BANDWIDTH.has(type)) && (
                    <div className="fm-switches">
                      {type === 'tuic' && (
                        <SwitchFieldRow
                          id={fid('zero_rtt_handshake')}
                          label="0-RTT 握手"
                          checked={!!vals.zero_rtt_handshake}
                          onCheckedChange={(checked) => setField('zero_rtt_handshake', checked)}
                        />
                      )}
                      {HAS_BANDWIDTH.has(type) && (
                        <SwitchFieldRow
                          id={fid('ignore_client_bandwidth')}
                          label="忽略客户端带宽"
                          checked={!!vals.ignore_client_bandwidth}
                          onCheckedChange={(checked) => setField('ignore_client_bandwidth', checked)}
                        />
                      )}
                    </div>
                  )}
                  {hasProtocolSchemaExtras && (
                    <SchemaFieldList
                      properties={protocolExtraSchemaProps}
                      value={rawExtra}
                      onChange={updateRawExtra}
                      idPrefix="inbound-proto"
                      onJsonErrorChange={handleSchemaJsonError}
                    />
                  )}

                  {showTransport && (
                    <>
                      <FormFieldItem id={fid('transport_type')} label="传输层" className="fm-full">
                        <FormSelect
                          id={fid('transport_type')}
                          value={vals.transport_type ?? 'tcp'}
                          options={[
                            { value: 'tcp', label: 'TCP' },
                            { value: 'ws', label: 'WebSocket' },
                            { value: 'httpupgrade', label: 'HTTPUpgrade' },
                            { value: 'grpc', label: 'gRPC' },
                            { value: 'http', label: 'HTTP' },
                            { value: 'quic', label: 'QUIC' },
                          ]}
                          onChange={(v) => setField('transport_type', v ?? 'tcp')}
                        />
                      </FormFieldItem>
                      {(transportType === 'ws' || transportType === 'httpupgrade') && (
                        <>
                          <FormFieldItem id={fid('ws_path')} label="路径">
                            <Input
                              id={fid('ws_path')}
                              className="ui-input mono h-9"
                              value={vals.ws_path ?? ''}
                              onChange={(e) => setField('ws_path', e.target.value)}
                            />
                          </FormFieldItem>
                          <FormFieldItem id={fid('ws_host')} label="Host">
                            <Input
                              id={fid('ws_host')}
                              className="ui-input mono h-9"
                              value={vals.ws_host ?? ''}
                              onChange={(e) => setField('ws_host', e.target.value)}
                            />
                          </FormFieldItem>
                          {transportType === 'ws' && (Boolean(maxEarlyData) || Boolean(earlyDataHeader)) && (
                            <>
                              <FormFieldItem id={fid('max_early_data')} label="Early Data 长度">
                                <NumberInput
                                  id={fid('max_early_data')}
                                  min={0}
                                  precision={0}
                                  value={vals.max_early_data}
                                  onChange={(v) => setField('max_early_data', v)}
                                />
                              </FormFieldItem>
                              <FormFieldItem id={fid('early_data_header')} label="Early Data 头">
                                <Input
                                  id={fid('early_data_header')}
                                  className="ui-input mono h-9"
                                  value={vals.early_data_header ?? ''}
                                  onChange={(e) => setField('early_data_header', e.target.value)}
                                />
                              </FormFieldItem>
                            </>
                          )}
                        </>
                      )}
                      {Object.keys(transportSchemaProps).length > 0 && (
                        <SchemaFieldList
                          properties={transportSchemaProps}
                          value={(rawExtra.transport && typeof rawExtra.transport === 'object' ? rawExtra.transport : {}) as Record<string, unknown>}
                          onChange={updateRawTransport}
                          idPrefix="inbound-tr"
                          onJsonErrorChange={handleSchemaJsonError}
                        />
                      )}
                    </>
                  )}

                  {type === 'trojan' && (
                    <>
                      <FormFieldItem id={fid('trojan_fallback_server')} label="回落服务器" error={fieldErrors.trojan_fallback_server}>
                        <Input
                          id={fid('trojan_fallback_server')}
                          className="ui-input mono h-9"
                          value={vals.trojan_fallback_server ?? ''}
                          onChange={(e) => setField('trojan_fallback_server', e.target.value)}
                        />
                      </FormFieldItem>
                      <FormFieldItem id={fid('trojan_fallback_port')} label="回落端口" error={fieldErrors.trojan_fallback_port}>
                        <NumberInput
                          id={fid('trojan_fallback_port')}
                          min={1}
                          max={65535}
                          precision={0}
                          className="mono"
                          value={vals.trojan_fallback_port}
                          onChange={(v) => setField('trojan_fallback_port', v)}
                        />
                      </FormFieldItem>
                    </>
                  )}

                  {showTLS && (
                    <>
                      <FormFieldItem id={fid('tls_mode')} label="TLS 模式" required error={fieldErrors.tls_mode} className="fm-full">
                        <Segmented
                          id={fid('tls_mode')}
                          aria-label="TLS 模式"
                          value={tlsMode}
                          options={tlsModeOptions()}
                          onChange={(v) => setField('tls_mode', v)}
                        />
                      </FormFieldItem>
                      {tlsMode === 'reality' && (
                        <>
                          <FormFieldItem
                            id={fid('reality_handshake_server')}
                            label="握手域名"
                            required
                            error={fieldErrors.reality_handshake_server}
                          >
                            <Input
                              id={fid('reality_handshake_server')}
                              className="ui-input mono h-9"
                              value={vals.reality_handshake_server ?? ''}
                              onChange={(e) => setField('reality_handshake_server', e.target.value)}
                            />
                          </FormFieldItem>
                          <FormFieldItem id={fid('reality_handshake_port')} label="握手端口">
                            <NumberInput
                              id={fid('reality_handshake_port')}
                              precision={0}
                              min={1}
                              max={65535}
                              className="mono"
                              value={vals.reality_handshake_port}
                              onChange={(v) => setField('reality_handshake_port', v)}
                            />
                          </FormFieldItem>
                          <FormFieldItem id={fid('tls_server_name')} label="SNI">
                            <Input
                              id={fid('tls_server_name')}
                              className="ui-input mono h-9"
                              value={vals.tls_server_name ?? ''}
                              onChange={(e) => setField('tls_server_name', e.target.value)}
                            />
                          </FormFieldItem>
                          <FormFieldItem
                            id={fid('reality_max_time_difference')}
                            label="时间差限制"
                            error={fieldErrors.reality_max_time_difference}
                          >
                            <Input
                              id={fid('reality_max_time_difference')}
                              className="ui-input mono h-9"
                              value={vals.reality_max_time_difference ?? ''}
                              onChange={(e) => setField('reality_max_time_difference', e.target.value)}
                            />
                          </FormFieldItem>
                        </>
                      )}
                      {tlsMode === 'acme' && (
                        <>
                          <FormFieldItem id={fid('acme_domain')} label="ACME 域名" required error={fieldErrors.acme_domain}>
                            <Input
                              id={fid('acme_domain')}
                              className="ui-input mono h-9"
                              value={vals.acme_domain ?? ''}
                              onChange={(e) => setField('acme_domain', e.target.value)}
                            />
                          </FormFieldItem>
                          <FormFieldItem id={fid('acme_email')} label="ACME 邮箱">
                            <Input
                              id={fid('acme_email')}
                              className="ui-input h-9"
                              value={vals.acme_email ?? ''}
                              onChange={(e) => setField('acme_email', e.target.value)}
                            />
                          </FormFieldItem>
                          <FormFieldItem id={fid('tls_alpn')} label="ALPN" className="fm-full">
                            <Input
                              id={fid('tls_alpn')}
                              className="ui-input mono h-9"
                              value={vals.tls_alpn ?? ''}
                              onChange={(e) => setField('tls_alpn', e.target.value)}
                            />
                          </FormFieldItem>
                        </>
                      )}
                      {tlsMode === 'tls' && (
                        <>
                          <FormFieldItem
                            id={fid('tls_cert_path')}
                            label="证书路径"
                            required={!hasInlineCert}
                            error={fieldErrors.tls_cert_path}
                          >
                            <Input
                              id={fid('tls_cert_path')}
                              className="ui-input mono h-9"
                              value={vals.tls_cert_path ?? ''}
                              onChange={(e) => setField('tls_cert_path', e.target.value)}
                            />
                          </FormFieldItem>
                          <FormFieldItem
                            id={fid('tls_key_path')}
                            label="私钥路径"
                            required={!hasInlineCert}
                            error={fieldErrors.tls_key_path}
                          >
                            <Input
                              id={fid('tls_key_path')}
                              className="ui-input mono h-9"
                              value={vals.tls_key_path ?? ''}
                              onChange={(e) => setField('tls_key_path', e.target.value)}
                            />
                          </FormFieldItem>
                          <FormFieldItem id={fid('tls_server_name')} label="SNI">
                            <Input
                              id={fid('tls_server_name')}
                              className="ui-input mono h-9"
                              value={vals.tls_server_name ?? ''}
                              onChange={(e) => setField('tls_server_name', e.target.value)}
                            />
                          </FormFieldItem>
                          <FormFieldItem id={fid('tls_alpn')} label="ALPN">
                            <Input
                              id={fid('tls_alpn')}
                              className="ui-input mono h-9"
                              value={vals.tls_alpn ?? ''}
                              onChange={(e) => setField('tls_alpn', e.target.value)}
                            />
                          </FormFieldItem>
                          <div className="fm-switches">
                            <SwitchFieldRow
                              id={fid('tls_insecure')}
                              label="客户端跳过证书校验"
                              checked={!!vals.tls_insecure}
                              onCheckedChange={(checked) => setField('tls_insecure', checked)}
                            />
                          </div>
                        </>
                      )}
                      {tlsMode === 'self' && (
                        <>
                          <FormFieldItem id={fid('tls_server_name')} label="SNI">
                            <Input
                              id={fid('tls_server_name')}
                              className="ui-input mono h-9"
                              value={vals.tls_server_name ?? ''}
                              onChange={(e) => setField('tls_server_name', e.target.value)}
                            />
                          </FormFieldItem>
                          <FormFieldItem id={fid('tls_alpn')} label="ALPN">
                            <Input
                              id={fid('tls_alpn')}
                              className="ui-input mono h-9"
                              value={vals.tls_alpn ?? ''}
                              onChange={(e) => setField('tls_alpn', e.target.value)}
                            />
                          </FormFieldItem>
                        </>
                      )}
                    </>
                  )}

                  {showTLSFingerprint && (
                    <FormFieldItem id={fid('tls_fingerprint')} label="订阅 uTLS 指纹" className="fm-full">
                      <FormSelect
                        id={fid('tls_fingerprint')}
                        allowClear
                        value={vals.tls_fingerprint}
                        options={['chrome', 'firefox', 'safari', 'ios', 'random', 'randomized'].map((v) => ({ value: v, label: v }))}
                        onChange={(v) => setField('tls_fingerprint', v)}
                      />
                    </FormFieldItem>
                  )}
                  {(type === 'vless' || type === 'anytls') && (
                    <div className="fm-switches">
                      {type === 'vless' && (
                        <SwitchFieldRow
                          id={fid('packet_encoding')}
                          label="订阅 UDP xudp"
                          checked={!vals.packet_encoding || vals.packet_encoding === 'xudp'}
                          onCheckedChange={(checked) => setField('packet_encoding', checked ? 'xudp' : 'none')}
                        />
                      )}
                      {type === 'anytls' && (
                        <SwitchFieldRow
                          id={fid('anytls_udp_over_stream')}
                          label="订阅 UDP over Stream"
                          checked={!!vals.anytls_udp_over_stream}
                          onCheckedChange={(checked) => setField('anytls_udp_over_stream', checked)}
                        />
                      )}
                    </div>
                  )}

                  {Object.keys(tlsAdvSchemaProps).length > 0 && (
                    <SchemaFieldList
                      properties={tlsAdvSchemaProps}
                      value={(rawExtra.tls && typeof rawExtra.tls === 'object' ? rawExtra.tls : {}) as Record<string, unknown>}
                      onChange={updateRawTls}
                      idPrefix="inbound-tls"
                      onJsonErrorChange={handleSchemaJsonError}
                    />
                  )}
                  {Object.keys(otherParamsSchemaProps).length > 0 && (
                    <SchemaFieldList
                      properties={otherParamsSchemaProps}
                      value={rawExtra}
                      onChange={updateRawExtra}
                      idPrefix="inbound-other"
                      onJsonErrorChange={handleSchemaJsonError}
                    />
                  )}
                </div>
              </form>
            )}
          </fieldset>
        </div>
        <footer className="ui-modal-footer">
          <Button type="button" variant="outline" disabled={submitting} onClick={onClose}>
            取消
          </Button>
          <Button type="button" loading={submitting} onClick={() => void submit()}>
            保存
          </Button>
        </footer>
      </DialogContent>
    </Dialog>
  )
}

export function FormGroup({ title, extra, panel, children }: {
  title: ReactNode
  extra?: ReactNode
  panel?: 'inbound' | 'outbound'
  children: ReactNode
}) {
  if (title === '基本' || title === '动作') {
    return <section className="fm-group fm-group-basic">
      <h3 className="fm-group-title">{title}{extra && <small>{extra}</small>}</h3>
      <div className="fm-grid" data-panel={panel}>{children}</div>
    </section>
  }
  return <section className="fm-group fm-group-open">
    <h3 className="fm-group-title">{title}{extra && <small>{extra}</small>}</h3>
    <div className="fm-grid" data-panel={panel}>{children}</div>
  </section>
}

// Validation failed: bring the first invalid field into view inside the
// scrolling modal body.
export function scrollToFirstError(
  form: { scrollToField: (name: (string | number)[], options?: ScrollIntoViewOptions) => void },
  err: unknown,
) {
  const name = (err as { errorFields?: { name: (string | number)[] }[] })?.errorFields?.[0]?.name
  if (name) {
    // Fields remain mounted inside collapsed sections. Reveal them before
    // scrolling, including validation errors that have not painted yet.
    document.querySelectorAll<HTMLDetailsElement>('details.fm-group').forEach((group) => { group.open = true })
    form.scrollToField(name, { block: 'center', behavior: 'smooth' })
  }
}
