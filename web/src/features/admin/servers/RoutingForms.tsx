import { useEffect, useId, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { Check, ChevronDown, Plus, X } from 'lucide-react'
import { Alert } from '../../../components/ui/alert'
import { Button } from '../../../components/ui/button'
import { Dialog, DialogContent, DialogTitle } from '../../../components/ui/dialog'
import { Input } from '../../../components/ui/input'
import { Popover, PopoverContent, PopoverTrigger } from '../../../components/ui/popover'
import { Segmented } from '../../../components/ui/segmented'
import { Switch } from '../../../components/ui/switch'
import {
  createOutbound,
  createRule,
  errMsg,
  isCanceledRequest,
  listSharedRuleSets,
  updateOutbound,
  updateRule,
} from '../../../lib/api'
import { applyWithToast } from '../../../lib/configApply'
import type { Outbound, OutboundType, RouteRule, RuleMatch, RuleSet } from '../../../lib/types'
import { cn, randomBase64, randomHex, randomUUID, SHADOWSOCKS_METHODS, ss2022KeyLen, validateGoDuration } from '../../../lib/util'
import { buildOutboundBody, TLS_REQUIRED_OUT, TRANSPORT_OUT, transportHost } from '../../../lib/outboundForm'
import {
  FormFieldItem,
  FormGroup,
  FormSelect,
  NumberInput,
  PasswordInput,
  SwitchFieldRow,
  type FormSelectOption,
} from './InboundForm'
import '../../../styles/forms.css'
import { OutboundImport, type NodeImportMode } from './OutboundImport'
import { Pills } from '../../../components/PageShell'
import { EditorModeToggle } from '../../../components/EditorModeToggle'
import { JsonCodeEditor } from '../../../components/JsonCodeEditor'
import { SchemaFieldList } from '../../../components/SchemaFormFields'
import {
  cloneJson,
  pickPopulatedSchemaProps,
  resolveVariantProperties,
  useSingboxSchemas,
  validateObjectBySchema,
  type JSONSchema,
} from '../../../lib/singboxSchema'
import { OUTBOUND_PROTOCOL_TYPES, toProtocolOptions } from '../../../lib/protocols'

const OUT_TYPES: { value: OutboundType; label: string }[] = toProtocolOptions(OUTBOUND_PROTOCOL_TYPES)

type OutboundSourceMode = 'manual' | NodeImportMode
type FormVals = Record<string, any>

const UUID_OUT = new Set<OutboundType>(['vless', 'vmess', 'tuic'])
const PW_OUT = new Set<OutboundType>(['trojan', 'hysteria2', 'tuic', 'anytls'])
const TUIC_CC = ['cubic', 'new_reno', 'bbr']
const EXTENDED_OUT_TRANSPORTS = new Set(['ws', 'httpupgrade', 'grpc', 'http', 'quic'])
const SCHEMA_OUT_PRIMARY_PROTO_KEYS = new Set(['version', 'up_mbps', 'down_mbps'])
const SCHEMA_OUT_TLS_STANDARD_KEYS = new Set(['enabled', 'server_name', 'insecure', 'alpn', 'utls', 'reality'])
const SCHEMA_OUT_TOP_EXCLUDES = new Set([
  'type', 'tag', 'server', 'server_port', 'uuid', 'username', 'password', 'psk',
  'method', 'flow', 'security', 'alter_id', 'congestion_control',
  'zero_rtt_handshake', 'obfs', 'reuse', 'obfs_mode', 'obfs_host', 'mode',
  'tls', 'transport',
])

function MultiSelect({
  id,
  'aria-label': ariaLabel,
  mode = 'multiple',
  value = [],
  options,
  onChange,
  placeholder,
  allowClear,
  disabled,
  className,
}: {
  id?: string
  'aria-label'?: string
  mode?: 'multiple' | 'tags'
  value?: string[]
  options: FormSelectOption<string>[]
  onChange?: (next: string[]) => void
  placeholder?: string
  allowClear?: boolean
  disabled?: boolean
  className?: string
}) {
  const [open, setOpen] = useState(false)
  const [draft, setDraft] = useState('')
  const labelMap = useMemo(() => new Map(options.map((opt) => [opt.value, opt.label])), [options])

  const toggle = (val: string) => {
    if (value.includes(val)) {
      onChange?.(value.filter((item) => item !== val))
    } else {
      onChange?.([...value, val])
    }
  }

  const addDraftTag = () => {
    const trimmed = draft.trim()
    if (!trimmed) return
    if (!value.includes(trimmed)) onChange?.([...value, trimmed])
    setDraft('')
  }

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
            'ui-select-selector flex min-h-9 w-full flex-wrap items-center justify-between gap-1.5 rounded-lg border border-[var(--inbound-line-strong,var(--console-border-strong))] bg-[var(--inbound-field,var(--console-container))] px-2.5 py-1 text-left text-[13px] text-[var(--inbound-ink,var(--console-ink))] shadow-xs outline-none disabled:cursor-not-allowed disabled:opacity-50',
            className,
          )}
        >
          <span className="flex min-w-0 flex-1 flex-wrap items-center gap-1">
            {value.length === 0 ? (
              <span className="px-0.5 text-[var(--inbound-faint,var(--console-faint))]">{placeholder ?? ''}</span>
            ) : (
              value.map((val) => (
                <span
                  key={val}
                  className="inline-flex max-w-full items-center gap-1 rounded border border-[var(--console-border)] bg-[var(--console-surface)] px-1.5 py-0.5 text-xs text-[var(--console-ink)]"
                >
                  <span className="truncate">{labelMap.get(val) ?? val}</span>
                  {!disabled && (
                    <span
                      role="button"
                      tabIndex={-1}
                      aria-label={`移除 ${val}`}
                      className="inline-flex size-3.5 items-center justify-center rounded hover:bg-[var(--console-hover)]"
                      onClick={(e) => {
                        e.stopPropagation()
                        onChange?.(value.filter((item) => item !== val))
                      }}
                    >
                      <X className="size-3" />
                    </span>
                  )}
                </span>
              ))
            )}
          </span>
          <span className="flex shrink-0 items-center gap-1">
            {allowClear && value.length > 0 && !disabled && (
              <span
                role="button"
                tabIndex={-1}
                aria-label="清空"
                className="inline-flex size-4 items-center justify-center rounded text-[var(--console-faint)] hover:text-[var(--console-ink)]"
                onClick={(e) => {
                  e.stopPropagation()
                  onChange?.([])
                }}
              >
                <X className="size-3.5" />
              </span>
            )}
            <ChevronDown className="size-4 text-[var(--console-faint)]" />
          </span>
        </button>
      </PopoverTrigger>
      <PopoverContent align="start" className="w-[var(--radix-popover-trigger-width)] min-w-[180px] p-1.5">
        {mode === 'tags' && (
          <div className="mb-1.5 flex items-center gap-1">
            <Input
              value={draft}
              placeholder="输入后回车添加"
              className="h-8 text-xs"
              onChange={(e) => setDraft(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === 'Enter') {
                  e.preventDefault()
                  addDraftTag()
                }
              }}
            />
            <Button type="button" size="sm" variant="outline" className="h-8 px-2 text-xs" onClick={addDraftTag}>
              添加
            </Button>
          </div>
        )}
        <div role="listbox" aria-multiselectable="true" className="max-h-56 overflow-y-auto">
          {options.length === 0 ? (
            <div className="px-2 py-2 text-center text-xs text-muted-foreground">暂无选项</div>
          ) : (
            options.map((opt) => {
              const isSelected = value.includes(opt.value)
              return (
                <button
                  key={opt.value}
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
                    toggle(opt.value)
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

function compactOutboundMultiplexSchema(schema: JSONSchema): JSONSchema {
  if (!schema.properties) return schema
  const { enabled, protocol, padding } = schema.properties
  return {
    ...schema,
    properties: {
      ...(enabled ? { enabled } : {}),
      ...(protocol ? { protocol } : {}),
      ...(padding ? { padding } : {}),
    },
  }
}

function outboundToForm(outbound: Outbound | null): FormVals {
  if (!outbound) {
    return {
      type: 'shadowsocks' as OutboundType,
      method: '2022-blake3-aes-128-gcm',
      server_port: undefined,
      tls: false,
      tls_mode: 'none',
      tls_alpn: '',
      tls_fingerprint: 'chrome',
      reality_server_name: '',
      reality_public_key: '',
      reality_short_id: '',
      flow: '',
      packet_encoding: 'xudp',
      vmess_security: 'auto',
      vmess_alter_id: 0,
      congestion_control: 'cubic',
      tuic_udp_relay_mode: 'native',
      zero_rtt_handshake: false,
      snell_version: 4,
      obfs_type: '',
      gecko_min_packet_size: undefined,
      gecko_max_packet_size: undefined,
      snell_reuse: false,
      snell_network: 'tcp',
      snell_obfs_mode: 'none',
      snell_obfs_host: '',
      snell_mode: '',
      transport_type: 'tcp',
    }
  }
  const s = outbound.settings || {}
  const inner = s.settings || {}
  return {
    tag: outbound.tag,
    type: outbound.type,
    server: s.server,
    server_port: s.server_port,
    username: s.username ?? inner.username,
    uuid: s.uuid,
    password: s.password ?? (outbound.type === 'snell' ? inner.snell_psk : (outbound.type === 'socks' || outbound.type === 'http') ? inner.password : undefined),
    method: inner.method ?? '2022-blake3-aes-128-gcm',
    ss_psk: inner.ss_server_psk ?? s.password,
    tls: TLS_REQUIRED_OUT.has(outbound.type) || !!inner.tls?.enabled,
    sni: inner.tls?.server_name,
    insecure: inner.tls?.insecure,
    flow: inner.flow ?? '',
    packet_encoding: inner.packet_encoding ?? 'xudp',
    tls_mode: inner.tls?.reality?.enabled ? 'reality' : (inner.tls?.enabled ? 'tls' : 'none'),
    tls_alpn: inner.tls?.alpn?.join(', '),
    tls_fingerprint: inner.tls?.fingerprint ?? 'chrome',
    reality_server_name: inner.tls?.server_name || '',
    reality_public_key: inner.tls?.reality?.public_key || '',
    reality_short_id: inner.tls?.reality?.short_id?.join(', '),
    vmess_security: inner.vmess_security ?? 'auto',
    vmess_alter_id: inner.vmess_alter_id ?? 0,
    congestion_control: inner.congestion_control ?? 'cubic',
    tuic_udp_relay_mode: (inner.raw?.udp_relay_mode as string) ?? inner.tuic_udp_relay_mode ?? 'native',
    zero_rtt_handshake: !!inner.zero_rtt_handshake,
    obfs_type: inner.obfs_type ?? (inner.obfs_password ? 'salamander' : ''),
    obfs_password: inner.obfs_password,
    gecko_min_packet_size: inner.gecko_min_packet_size,
    gecko_max_packet_size: inner.gecko_max_packet_size,
    snell_version: inner.snell_version === 6 ? 6 : 4,
    snell_reuse: !!inner.snell_reuse,
    snell_network: inner.snell_network ?? 'tcp',
    snell_obfs_mode: inner.snell_obfs_mode ?? 'none',
    snell_obfs_host: inner.snell_obfs_host ?? '',
    snell_mode: inner.snell_mode ?? '',
    transport_type: inner.transport?.type && EXTENDED_OUT_TRANSPORTS.has(inner.transport.type) ? inner.transport.type : 'tcp',
    ws_path: inner.transport?.path,
    ws_host: transportHost(inner.transport?.headers),
  }
}

// ---------------- Outbound 出站 ----------------

export function OutboundForm({
  serverId,
  outbound,
  open,
  onClose,
  onSaved,
}: {
  serverId: number
  outbound: Outbound | null
  open: boolean
  onClose: () => void
  onSaved: () => void
}) {
  const formUid = useId()
  const fid = (name: string) => `${formUid}-${name}`
  const importFormId = useId()
  const [vals, setVals] = useState<FormVals>(() => outboundToForm(outbound))
  const [fieldErrors, setFieldErrors] = useState<Record<string, string>>({})
  const [importReady, setImportReady] = useState(false)
  const [source, setSource] = useState<OutboundSourceMode>('manual')
  const [submitting, setSubmitting] = useState(false)
  const [rawExtra, setRawExtra] = useState<Record<string, unknown>>({})
  const [stickyTopKeys, setStickyTopKeys] = useState<Set<string>>(() => new Set())
  const [stickyTransportKeys, setStickyTransportKeys] = useState<Set<string>>(() => new Set())
  const [stickyTlsKeys, setStickyTlsKeys] = useState<Set<string>>(() => new Set())
  const [schemaJsonErrors, setSchemaJsonErrors] = useState<Record<string, string>>({})
  const [extraJsonErrorMsg, setExtraJsonErrorMsg] = useState('')
  const schemas = useSingboxSchemas(open)
  const submitLock = useRef(false)
  const submitSessionRef = useRef(0)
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

  const type: OutboundType = (vals.type as OutboundType) ?? 'shadowsocks'
  const tlsMode = (vals.tls_mode as string) ?? 'none'
  const transportType = (vals.transport_type as string) ?? 'tcp'
  const snellVersion = (vals.snell_version as number) ?? 4
  const snellObfsMode = (vals.snell_obfs_mode as string) ?? 'none'
  const hysteriaObfsType = (vals.obfs_type as string) ?? ''

  const variantProps = useMemo(
    () => resolveVariantProperties(schemas.outbound, type),
    [schemas.outbound, type],
  )
  const protocolExtraSchemaProps = useMemo(() => {
    const out: Record<string, JSONSchema> = {}
    for (const [k, v] of Object.entries(variantProps)) {
      if (SCHEMA_OUT_TOP_EXCLUDES.has(k)) continue
      if (type !== 'vless' && k === 'packet_encoding') continue
      if (type === 'snell' && k === 'version') continue
      if (SCHEMA_OUT_PRIMARY_PROTO_KEYS.has(k)) out[k] = v
    }
    return out
  }, [variantProps, type])
  const topSchemaCandidates = useMemo(() => {
    const candidates: Record<string, JSONSchema> = {}
    for (const [k, v] of Object.entries(variantProps)) {
      if (SCHEMA_OUT_TOP_EXCLUDES.has(k)) continue
      if (type === 'vless' && k === 'packet_encoding') continue
      if (type === 'snell' && (k === 'version' || k === 'network')) continue
      if (SCHEMA_OUT_PRIMARY_PROTO_KEYS.has(k)) continue
      candidates[k] = k === 'multiplex' ? compactOutboundMultiplexSchema(v) : v
    }
    return candidates
  }, [variantProps, type])
  const otherParamsSchemaProps = useMemo(
    () => pickPopulatedSchemaProps(topSchemaCandidates, rawExtra, stickyTopKeys),
    [topSchemaCandidates, rawExtra, stickyTopKeys],
  )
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
      if (!SCHEMA_OUT_TLS_STANDARD_KEYS.has(k)) candidates[k] = v
    }
    return pickPopulatedSchemaProps(candidates, (rawExtra.tls && typeof rawExtra.tls === 'object' ? rawExtra.tls : {}) as Record<string, unknown>, stickyTlsKeys)
  }, [variantProps, rawExtra.tls, stickyTlsKeys])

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
  }, [open, serverId, outbound?.id])

  useEffect(() => {
    if (!open) return
    setSource('manual')
    setImportReady(false)
    setDirty(false)
    setVals(outboundToForm(outbound))
    setFieldErrors({})
    const inner = outbound?.settings?.settings
    const seededRaw = cloneJson((inner?.raw ?? {}) as Record<string, unknown>)
    if (inner?.up_mbps && seededRaw.up_mbps === undefined) seededRaw.up_mbps = inner.up_mbps
    if (inner?.down_mbps && seededRaw.down_mbps === undefined) seededRaw.down_mbps = inner.down_mbps
    if (inner?.heartbeat && seededRaw.heartbeat === undefined) seededRaw.heartbeat = inner.heartbeat
    if (inner?.zero_rtt_handshake !== undefined && seededRaw.zero_rtt_handshake === undefined) seededRaw.zero_rtt_handshake = inner.zero_rtt_handshake
    if (inner?.tuic_udp_relay_mode && seededRaw.udp_relay_mode === undefined) seededRaw.udp_relay_mode = inner.tuic_udp_relay_mode
    if (inner?.http_path && seededRaw.path === undefined) seededRaw.path = inner.http_path
    if (inner?.http_headers && Object.keys(inner.http_headers).length > 0 && seededRaw.headers === undefined) seededRaw.headers = cloneJson(inner.http_headers)
    setRawExtra(seededRaw)
    const initProps = resolveVariantProperties(schemas.outbound, (outbound?.type ?? 'shadowsocks') as OutboundType)
    const initTop: Record<string, JSONSchema> = {}
    for (const [k, schema] of Object.entries(initProps)) {
      if (!SCHEMA_OUT_TOP_EXCLUDES.has(k) && !SCHEMA_OUT_PRIMARY_PROTO_KEYS.has(k)) {
        initTop[k] = k === 'multiplex' ? compactOutboundMultiplexSchema(schema) : schema
      }
    }
    setStickyTopKeys(new Set(Object.keys(pickPopulatedSchemaProps(initTop, seededRaw))))
    const seededTr = (seededRaw.transport && typeof seededRaw.transport === 'object' ? seededRaw.transport : {}) as Record<string, unknown>
    setStickyTransportKeys(new Set(Object.keys(pickPopulatedSchemaProps(initProps.transport?.properties ?? {}, seededTr))))
    const seededTls = (seededRaw.tls && typeof seededRaw.tls === 'object' ? seededRaw.tls : {}) as Record<string, unknown>
    const initTls: Record<string, JSONSchema> = {}
    for (const [k, schema] of Object.entries(initProps.tls?.properties ?? {})) {
      if (!SCHEMA_OUT_TLS_STANDARD_KEYS.has(k)) initTls[k] = schema
    }
    setStickyTlsKeys(new Set(Object.keys(pickPopulatedSchemaProps(initTls, seededTls))))
    setSchemaJsonErrors({})
    setExtraJsonErrorMsg('')
  }, [open, outbound])

  const handleSchemaJsonError = (fieldKey: string, err: string | null) => {
    setExtraJsonErrorMsg('')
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

  const validateOutbound = (v: FormVals): Record<string, string> => {
    const errs: Record<string, string> = {}
    const t = (v.type as OutboundType) ?? 'shadowsocks'
    if (!t) errs.type = '请选择协议'
    if (v.server_port === undefined || v.server_port === null || v.server_port === '') {
      errs.server_port = '请填写落地服务器的端口'
    }
    if (!String(v.server || '').trim()) errs.server = '请填写地址'
    if (!String(v.tag || '').trim()) errs.tag = '请填写标签'
    if (t === 'shadowsocks') {
      if (!v.method) errs.method = '请选择加密方式'
      if (!String(v.ss_psk || '').trim()) errs.ss_psk = '必填'
    }
    if (UUID_OUT.has(t) && !String(v.uuid || '').trim()) errs.uuid = '必填'
    if (PW_OUT.has(t) && !String(v.password || '').trim()) errs.password = '必填'
    if (t === 'snell') {
      if (!String(v.password || '').trim()) {
        errs.password = '必填'
      } else {
        const bytes = new TextEncoder().encode(String(v.password)).length
        if (v.snell_version === 6 && bytes > 0 && (bytes < 12 || bytes > 255)) {
          errs.password = 'Snell v6 的 PSK 长度必须在 12-255 字节之间'
        }
      }
      if (!v.snell_version) errs.snell_version = '请选择版本'
    }
    if (t === 'socks' || t === 'http') {
      if (v.password && !String(v.username || '').trim()) errs.username = '填写密码时必须同时填写用户名'
      if (String(v.username || '').trim() && !v.password) errs.password = '填写用户名时必须同时填写密码'
    }
    if (t === 'vmess') {
      if (!v.vmess_security) errs.vmess_security = '请选择客户端加密'
      if (v.vmess_alter_id === undefined || v.vmess_alter_id === null) errs.vmess_alter_id = '请填写 Alter ID'
    }
    if (t === 'tuic' && !v.congestion_control) errs.congestion_control = '请选择拥塞控制'
    if (t === 'vless' && v.tls_mode === 'reality') {
      if (!String(v.reality_server_name || '').trim()) errs.reality_server_name = 'REALITY 需要伪装域名'
      if (!String(v.reality_public_key || '').trim()) errs.reality_public_key = '请输入 REALITY 公钥'
    }
    return errs
  }

  const submit = async () => {
    if (!open || submitLock.current) return
    submitLock.current = true
    const session = submitSessionRef.current
    setSubmitting(true)
    try {
      setExtraJsonErrorMsg('')
      const errs = validateOutbound(vals)
      setFieldErrors(errs)
      const firstErrKey = Object.keys(errs)[0]
      if (firstErrKey) {
        document.querySelectorAll<HTMLDetailsElement>('details.fm-group').forEach((group) => { group.open = true })
        document.getElementById(fid(firstErrKey))?.scrollIntoView({ block: 'center', behavior: 'smooth' })
        return
      }
      const badJson = Object.values(schemaJsonErrors)[0]
      if (badJson) {
        setExtraJsonErrorMsg(badJson)
        return
      }
      const v = vals
      const schemaErr = validateObjectBySchema(schemas.outbound, {
        ...rawExtra,
        type: v.type,
        ...(v.tag ? { tag: String(v.tag).trim() } : {}),
        ...(v.server ? { server: String(v.server).trim() } : {}),
        ...(v.server_port ? { server_port: v.server_port } : {}),
      })
      if (schemaErr) {
        setExtraJsonErrorMsg(schemaErr)
        return
      }
      if (session !== submitSessionRef.current) return
      const body = buildOutboundBody(outbound, v as Record<string, any> & { type: OutboundType }, rawExtra)
      const editing = outbound
      const saved = await applyWithToast(`outbound-${editing ? editing.id : 'new'}`, () =>
        editing ? updateOutbound(serverId, editing.id, body) : createOutbound(serverId, body),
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

  const showGenericTLS = type !== 'shadowsocks' && type !== 'socks' && type !== 'vless' && type !== 'snell'
  const hasProtocolSchemaExtras = Object.keys(protocolExtraSchemaProps).length > 0
  const hasParams = type === 'vless' || type === 'vmess' || type === 'tuic' || type === 'hysteria2' || type === 'snell' || hasProtocolSchemaExtras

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
            {outbound ? '编辑出站' : '新增出站'}
          </DialogTitle>
        </header>
        <div className="ui-modal-body overflow-y-auto">
          {outbound?.source_kind && (
            <Alert variant="info" className="fm-edit-follow-hint">
              手动保存后将转为固定配置，不再跟随源节点。
            </Alert>
          )}
          {!outbound && (
            <fieldset className="fm-source-picker" disabled={submitting}>
              <Pills
                label="出站来源"
                active={source}
                items={[
                  { key: 'manual', label: '手动配置' },
                  { key: 'panel', label: '面板节点' },
                  { key: 'external', label: '外部节点' },
                  { key: 'uri', label: 'URI 导入' },
                ]}
                onChange={(value) => { setImportReady(false); setSource(value as OutboundSourceMode) }}
              />
            </fieldset>
          )}
          {!outbound && source !== 'manual' ? (
            <OutboundImport
              key={`${serverId}-${source}`}
              serverId={serverId}
              mode={source}
              onClose={onClose}
              onSaved={onSaved}
              onSavingChange={setSubmitting}
              formId={importFormId}
              onReadyChange={setImportReady}
            />
          ) : (
            <fieldset disabled={submitting} aria-busy={submitting} className="inbound-compact-fieldset">
              <form
                className="fm-form inbound-compact-form"
                onSubmit={(e) => { e.preventDefault(); void submit() }}
              >
                {extraJsonErrorMsg && <Alert variant="destructive" className="mb-3">{extraJsonErrorMsg}</Alert>}
                <div className="fm-grid" data-panel="outbound">
                  <FormFieldItem id={fid('type')} label="协议" required error={fieldErrors.type}>
                    <FormSelect
                      id={fid('type')}
                      value={type}
                      options={OUT_TYPES}
                      onChange={(next) => {
                        if (!next) return
                        setRawExtra({})
                        setStickyTopKeys(new Set())
                        setStickyTransportKeys(new Set())
                        setStickyTlsKeys(new Set())
                        setSchemaJsonErrors({})
                        setExtraJsonErrorMsg('')
                        setFieldErrors({})
                        patchFields({
                          type: next,
                          ...(TLS_REQUIRED_OUT.has(next) ? { tls: true } : {}),
                        })
                      }}
                    />
                  </FormFieldItem>
                  <FormFieldItem id={fid('server_port')} label="端口" required error={fieldErrors.server_port}>
                    <NumberInput
                      id={fid('server_port')}
                      precision={0}
                      min={1}
                      max={65535}
                      className="mono"
                      value={vals.server_port}
                      onChange={(v) => setField('server_port', v)}
                    />
                  </FormFieldItem>
                  <FormFieldItem id={fid('server')} label="地址" required error={fieldErrors.server}>
                    <Input
                      id={fid('server')}
                      className="ui-input mono h-9"
                      value={vals.server ?? ''}
                      onChange={(e) => setField('server', e.target.value)}
                    />
                  </FormFieldItem>
                  <FormFieldItem id={fid('tag')} label="标签" required error={fieldErrors.tag}>
                    <Input
                      id={fid('tag')}
                      className="ui-input h-9"
                      value={vals.tag ?? ''}
                      onChange={(e) => setField('tag', e.target.value)}
                    />
                  </FormFieldItem>
                  {type === 'shadowsocks' && (
                    <>
                      <FormFieldItem id={fid('method')} label="加密方式" required error={fieldErrors.method} className="fm-full">
                        <FormSelect
                          id={fid('method')}
                          value={vals.method}
                          options={SHADOWSOCKS_METHODS.map((m) => ({ value: m, label: m }))}
                          onChange={(v) => setField('method', v)}
                        />
                      </FormFieldItem>
                      <FormFieldItem id={fid('ss_psk')} label="密码 / PSK" required error={fieldErrors.ss_psk} className="fm-full">
                        <div className="flex items-center gap-1.5">
                          <Input
                            id={fid('ss_psk')}
                            className="ui-input mono h-9 flex-1"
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
                    </>
                  )}

                  {UUID_OUT.has(type) && (
                    <FormFieldItem id={fid('uuid')} label="UUID" required error={fieldErrors.uuid} className="fm-full">
                      <div className="flex items-center gap-1.5">
                        <Input
                          id={fid('uuid')}
                          className="ui-input mono h-9 flex-1"
                          value={vals.uuid ?? ''}
                          onChange={(e) => setField('uuid', e.target.value)}
                        />
                        <Button type="button" variant="outline" className="h-9 shrink-0 px-3 text-[13px]" onClick={() => setField('uuid', randomUUID())}>
                          随机
                        </Button>
                      </div>
                    </FormFieldItem>
                  )}
                  {PW_OUT.has(type) && (
                    <FormFieldItem id={fid('password')} label="密码" required error={fieldErrors.password} className="fm-full">
                      <div className="flex items-center gap-1.5">
                        <Input
                          id={fid('password')}
                          className="ui-input mono h-9 flex-1"
                          value={vals.password ?? ''}
                          onChange={(e) => setField('password', e.target.value)}
                        />
                        <Button type="button" variant="outline" className="h-9 shrink-0 px-3 text-[13px]" onClick={() => setField('password', randomHex(16))}>
                          随机
                        </Button>
                      </div>
                    </FormFieldItem>
                  )}
                  {type === 'snell' && (
                    <FormFieldItem id={fid('password')} label="PSK" required error={fieldErrors.password} className="fm-full">
                      <div className="flex items-center gap-1.5">
                        <Input
                          id={fid('password')}
                          className="ui-input mono h-9 flex-1"
                          value={vals.password ?? ''}
                          onChange={(e) => setField('password', e.target.value)}
                        />
                        <Button type="button" variant="outline" className="h-9 shrink-0 px-3 text-[13px]" onClick={() => setField('password', randomHex(16))}>
                          随机
                        </Button>
                      </div>
                    </FormFieldItem>
                  )}
                  {(type === 'socks' || type === 'http') && (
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

                  {hasParams && (
                    <>
                      {type === 'vless' && (
                        <>
                          <FormFieldItem id={fid('flow')} label="Flow">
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
                          <FormFieldItem id={fid('packet_encoding')} label="UDP 封包编码">
                            <FormSelect
                              id={fid('packet_encoding')}
                              value={vals.packet_encoding ?? 'xudp'}
                              options={[
                                { value: 'xudp', label: 'xudp' },
                                { value: 'packetaddr', label: 'packetaddr' },
                                { value: 'none', label: '不启用' },
                              ]}
                              onChange={(v) => setField('packet_encoding', v ?? 'xudp')}
                            />
                          </FormFieldItem>
                        </>
                      )}

                      {type === 'vmess' && (
                        <>
                          <FormFieldItem id={fid('vmess_security')} label="客户端加密" required error={fieldErrors.vmess_security}>
                            <FormSelect
                              id={fid('vmess_security')}
                              value={vals.vmess_security ?? 'auto'}
                              options={['auto', 'none', 'zero', 'aes-128-gcm', 'chacha20-poly1305', 'aes-128-cfb'].map((m) => ({ value: m, label: m }))}
                              onChange={(v) => setField('vmess_security', v ?? 'auto')}
                            />
                          </FormFieldItem>
                          <FormFieldItem id={fid('vmess_alter_id')} label="Alter ID" required error={fieldErrors.vmess_alter_id}>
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

                      {type === 'tuic' && (
                        <FormFieldItem id={fid('congestion_control')} label="拥塞控制" required error={fieldErrors.congestion_control} className="fm-full">
                          <FormSelect
                            id={fid('congestion_control')}
                            value={vals.congestion_control ?? 'cubic'}
                            options={TUIC_CC.map((v) => ({ value: v, label: v }))}
                            onChange={(v) => setField('congestion_control', v ?? 'cubic')}
                          />
                        </FormFieldItem>
                      )}

                      {type === 'hysteria2' && (
                        <>
                          <FormFieldItem id={fid('obfs_type')} label="混淆类型">
                            <FormSelect
                              id={fid('obfs_type')}
                              value={vals.obfs_type ?? ''}
                              options={[{ value: '', label: '无' }, { value: 'salamander', label: 'salamander' }, { value: 'gecko', label: 'gecko' }]}
                              onChange={(v) => setField('obfs_type', v ?? '')}
                            />
                          </FormFieldItem>
                          <FormFieldItem id={fid('obfs_password')} label="混淆密码">
                            <PasswordInput
                              id={fid('obfs_password')}
                              value={vals.obfs_password}
                              onChange={(v) => setField('obfs_password', v)}
                            />
                          </FormFieldItem>
                          {hysteriaObfsType === 'gecko' && (
                            <>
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

                      {type === 'snell' && (
                        <>
                          <FormFieldItem id={fid('snell_version')} label="版本" required error={fieldErrors.snell_version}>
                            <FormSelect<number>
                              id={fid('snell_version')}
                              value={vals.snell_version ?? 4}
                              options={[{ value: 4, label: 'v4' }, { value: 6, label: 'v6' }]}
                              onChange={(v) => setField('snell_version', v ?? 4)}
                            />
                          </FormFieldItem>
                          <FormFieldItem id={fid('snell_network')} label="网络">
                            <FormSelect
                              id={fid('snell_network')}
                              value={vals.snell_network ?? 'tcp'}
                              options={[
                                { value: 'tcp', label: 'TCP' },
                                { value: 'udp', label: 'UDP' },
                              ]}
                              onChange={(v) => setField('snell_network', v ?? 'tcp')}
                            />
                          </FormFieldItem>
                          {snellVersion === 4 ? (
                            <>
                              <FormFieldItem id={fid('snell_obfs_mode')} label="混淆" className={snellObfsMode === 'http' || snellObfsMode === 'tls' ? undefined : 'fm-full'}>
                                <FormSelect
                                  id={fid('snell_obfs_mode')}
                                  value={vals.snell_obfs_mode ?? 'none'}
                                  options={[{ value: 'none', label: 'none' }, { value: 'http', label: 'http' }, { value: 'tls', label: 'tls' }]}
                                  onChange={(v) => setField('snell_obfs_mode', v ?? 'none')}
                                />
                              </FormFieldItem>
                              {(snellObfsMode === 'http' || snellObfsMode === 'tls') && (
                                <FormFieldItem id={fid('snell_obfs_host')} label="混淆 Host">
                                  <Input
                                    id={fid('snell_obfs_host')}
                                    className="ui-input mono h-9"
                                    value={vals.snell_obfs_host ?? ''}
                                    onChange={(e) => setField('snell_obfs_host', e.target.value)}
                                  />
                                </FormFieldItem>
                              )}
                            </>
                          ) : (
                            <FormFieldItem id={fid('snell_mode')} label="模式" className="fm-full">
                              <FormSelect
                                id={fid('snell_mode')}
                                value={vals.snell_mode ?? ''}
                                options={[
                                  { value: '', label: 'default' },
                                  { value: 'unshaped', label: 'unshaped' },
                                  { value: 'unsafe-raw', label: 'unsafe-raw' },
                                ]}
                                onChange={(v) => setField('snell_mode', v ?? '')}
                              />
                            </FormFieldItem>
                          )}
                          <div className="fm-switches">
                            <SwitchFieldRow
                              id={fid('snell_reuse')}
                              label="连接复用"
                              checked={!!vals.snell_reuse}
                              onCheckedChange={(checked) => setField('snell_reuse', checked)}
                            />
                          </div>
                        </>
                      )}
                      {hasProtocolSchemaExtras && (
                        <SchemaFieldList
                          properties={protocolExtraSchemaProps}
                          value={rawExtra}
                          onChange={updateRawExtra}
                          idPrefix="outbound-proto"
                          onJsonErrorChange={handleSchemaJsonError}
                        />
                      )}
                    </>
                  )}

                  {TRANSPORT_OUT.has(type) && (
                    <>
                      <FormFieldItem id={fid('transport_type')} label="传输层" className="fm-full">
                        <FormSelect
                          id={fid('transport_type')}
                          value={transportType}
                          options={[
                            { value: 'tcp', label: 'TCP' },
                            { value: 'ws', label: 'WebSocket' },
                            { value: 'httpupgrade', label: 'HTTPUpgrade' },
                            { value: 'grpc', label: 'gRPC' },
                            { value: 'http', label: 'HTTP' },
                            { value: 'quic', label: 'QUIC' },
                          ]}
                          onChange={(nextType) => {
                            const nextVal = nextType ?? 'tcp'
                            setField('transport_type', nextVal)
                            setStickyTransportKeys(new Set())
                            setRawExtra((prev) => {
                              const next = { ...prev }
                              if (!nextVal || nextVal === 'tcp') {
                                delete next.transport
                              } else {
                                next.transport = { type: nextVal }
                              }
                              return next
                            })
                          }}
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
                        </>
                      )}
                      {Object.keys(transportSchemaProps).length > 0 && (
                        <SchemaFieldList
                          properties={transportSchemaProps}
                          value={(rawExtra.transport && typeof rawExtra.transport === 'object' ? rawExtra.transport : {}) as Record<string, unknown>}
                          onChange={updateRawTransport}
                          idPrefix="outbound-tr"
                          onJsonErrorChange={handleSchemaJsonError}
                        />
                      )}
                    </>
                  )}

                  {type === 'vless' && (
                    <>
                      <FormFieldItem id={fid('tls_mode')} label="TLS 模式" className={tlsMode === 'none' ? 'fm-full' : undefined}>
                        <FormSelect
                          id={fid('tls_mode')}
                          value={tlsMode}
                          options={[
                            { value: 'none', label: '不使用 TLS' },
                            { value: 'tls', label: 'TLS' },
                            { value: 'reality', label: 'REALITY' },
                          ]}
                          onChange={(v) => setField('tls_mode', v ?? 'none')}
                        />
                      </FormFieldItem>

                      {tlsMode === 'reality' && (
                        <>
                          <FormFieldItem id={fid('reality_server_name')} label="SNI" required error={fieldErrors.reality_server_name}>
                            <Input
                              id={fid('reality_server_name')}
                              className="ui-input mono h-9"
                              value={vals.reality_server_name ?? ''}
                              onChange={(e) => setField('reality_server_name', e.target.value)}
                            />
                          </FormFieldItem>
                          <FormFieldItem id={fid('reality_public_key')} label="公钥" required error={fieldErrors.reality_public_key} className="fm-full">
                            <Input
                              id={fid('reality_public_key')}
                              className="ui-input mono h-9"
                              value={vals.reality_public_key ?? ''}
                              onChange={(e) => setField('reality_public_key', e.target.value)}
                            />
                          </FormFieldItem>
                          <FormFieldItem id={fid('reality_short_id')} label="Short ID">
                            <Input
                              id={fid('reality_short_id')}
                              className="ui-input mono h-9"
                              value={vals.reality_short_id ?? ''}
                              onChange={(e) => setField('reality_short_id', e.target.value)}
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
                          <FormFieldItem id={fid('tls_fingerprint')} label="uTLS 指纹">
                            <FormSelect
                              id={fid('tls_fingerprint')}
                              value={vals.tls_fingerprint ?? 'chrome'}
                              options={['chrome', 'firefox', 'safari', 'ios', 'random', 'randomized'].map((v) => ({ value: v, label: v }))}
                              onChange={(v) => setField('tls_fingerprint', v ?? 'chrome')}
                            />
                          </FormFieldItem>
                        </>
                      )}

                      {tlsMode === 'tls' && (
                        <>
                          <FormFieldItem id={fid('sni')} label="SNI">
                            <Input
                              id={fid('sni')}
                              className="ui-input mono h-9"
                              value={vals.sni ?? ''}
                              onChange={(e) => setField('sni', e.target.value)}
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
                          <FormFieldItem id={fid('tls_fingerprint')} label="uTLS 指纹">
                            <FormSelect
                              id={fid('tls_fingerprint')}
                              value={vals.tls_fingerprint ?? 'chrome'}
                              options={['chrome', 'firefox', 'safari', 'ios', 'random', 'randomized'].map((v) => ({ value: v, label: v }))}
                              onChange={(v) => setField('tls_fingerprint', v ?? 'chrome')}
                            />
                          </FormFieldItem>
                          <div className="fm-switches">
                            <SwitchFieldRow
                              id={fid('insecure')}
                              label="跳过证书校验"
                              checked={!!vals.insecure}
                              onCheckedChange={(checked) => setField('insecure', checked)}
                            />
                          </div>
                        </>
                      )}
                    </>
                  )}

                  {showGenericTLS && (
                    <>
                      <FormFieldItem id={fid('sni')} label="SNI">
                        <Input
                          id={fid('sni')}
                          className="ui-input mono h-9"
                          value={vals.sni ?? ''}
                          onChange={(e) => setField('sni', e.target.value)}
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
                      <FormFieldItem id={fid('tls_fingerprint')} label="uTLS 指纹">
                        <FormSelect
                          id={fid('tls_fingerprint')}
                          value={vals.tls_fingerprint ?? 'chrome'}
                          options={['chrome', 'firefox', 'safari', 'ios', 'random', 'randomized'].map((v) => ({ value: v, label: v }))}
                          onChange={(v) => setField('tls_fingerprint', v ?? 'chrome')}
                        />
                      </FormFieldItem>
                      <div className="fm-switches">
                        <SwitchFieldRow
                          id={fid('tls')}
                          label="启用 TLS"
                          checked={!!vals.tls}
                          disabled={TLS_REQUIRED_OUT.has(type)}
                          onCheckedChange={(checked) => setField('tls', checked)}
                        />
                        <SwitchFieldRow
                          id={fid('insecure')}
                          label="跳过证书校验"
                          checked={!!vals.insecure}
                          onCheckedChange={(checked) => setField('insecure', checked)}
                        />
                      </div>
                    </>
                  )}
                  {Object.keys(tlsAdvSchemaProps).length > 0 && (
                    <SchemaFieldList
                      properties={tlsAdvSchemaProps}
                      value={(rawExtra.tls && typeof rawExtra.tls === 'object' ? rawExtra.tls : {}) as Record<string, unknown>}
                      onChange={updateRawTls}
                      idPrefix="outbound-tls"
                      onJsonErrorChange={handleSchemaJsonError}
                    />
                  )}
                  {Object.keys(otherParamsSchemaProps).length > 0 && (
                    <SchemaFieldList
                      properties={otherParamsSchemaProps}
                      value={rawExtra}
                      onChange={updateRawExtra}
                      idPrefix="outbound-other"
                      onJsonErrorChange={handleSchemaJsonError}
                    />
                  )}
                </div>
              </form>
            </fieldset>
          )}
        </div>
        <footer className="ui-modal-footer">
          {!outbound && source !== 'manual' ? (
            <>
              <Button type="button" variant="outline" disabled={submitting} onClick={onClose}>
                取消
              </Button>
              <Button type="submit" form={importFormId} disabled={!importReady} loading={submitting}>
                保存
              </Button>
            </>
          ) : (
            <>
              <Button type="button" variant="outline" disabled={submitting} onClick={onClose}>
                取消
              </Button>
              <Button type="button" loading={submitting} onClick={() => void submit()}>
                保存
              </Button>
            </>
          )}
        </footer>
      </DialogContent>
    </Dialog>
  )
}


// ---------------- Route rule (分流规则) ----------------

// splitLines 将 "a, b\nc" 拆分为 ["a","b","c"]（去首尾空白、过滤空值）
function splitLines(s: string | undefined): string[] {
  if (!s) return []
  return s
    .split(/[\n,]/)
    .map((x) => x.trim())
    .filter(Boolean)
}
const joinLines = (a?: string[]) => (a || []).join(', ')

function normalizeStringList(v: unknown): string[] {
  if (Array.isArray(v)) return v.map(String).filter(Boolean)
  if (typeof v === 'string' && v.trim()) return [v.trim()]
  return []
}

function normalizeParsedRuleNetwork(parsed: Record<string, unknown>) {
  if (typeof parsed.network !== 'string') return
  const trimmed = parsed.network.trim()
  if (trimmed) {
    parsed.network = [trimmed]
  } else {
    delete parsed.network
  }
}

function extraParamDefaultValue(schema: JSONSchema): unknown {
  if (schema.type === 'boolean' || schema['x-ui']?.widget === 'switch') return false
  if (schema.type === 'array') return []
  if (schema.type === 'object' || schema['x-ui']?.widget === 'json') return undefined
  if (schema.type === 'integer' || schema.type === 'number') return undefined
  return ''
}

function parseArrayLineDraft(raw: string, isIntArray: boolean): { values: (string | number)[]; error: string | null } {
  const vals = raw.split(/[\n,]/).map((x) => x.trim()).filter(Boolean)
  if (!isIntArray) return { values: vals, error: null }
  const out: number[] = []
  for (const item of vals) {
    if (!/^-?\d+$/.test(item)) {
      return { values: out, error: '请输入整数，多个值用逗号分隔' }
    }
    const n = Number(item)
    if (!Number.isSafeInteger(n)) {
      return { values: out, error: '请输入有效整数' }
    }
    out.push(n)
  }
  return { values: out, error: null }
}

function ArrayLineParamInput({
  label,
  placeholder,
  isIntArray,
  value,
  onChange,
  onErrorChange,
}: {
  label: string
  placeholder?: string
  isIntArray: boolean
  value: unknown
  onChange: (next: (string | number)[]) => void
  onErrorChange?: (error: string | null) => void
}) {
  const items = useMemo(() => (Array.isArray(value) ? value.map(String) : []), [value])
  const serialized = useMemo(
    () => JSON.stringify(isIntArray ? items.map(Number).filter((n) => Number.isInteger(n)) : items),
    [items, isIntArray],
  )
  const [draft, setDraft] = useState(() => items.join(', '))
  const [inputError, setInputError] = useState('')
  const lastEmittedRef = useRef<string>(serialized)
  const onErrorChangeRef = useRef(onErrorChange)
  onErrorChangeRef.current = onErrorChange

  useEffect(() => () => {
    onErrorChangeRef.current?.(null)
  }, [])

  useEffect(() => {
    if (serialized !== lastEmittedRef.current) {
      lastEmittedRef.current = serialized
      setDraft(items.join(', '))
      setInputError('')
      onErrorChangeRef.current?.(null)
    }
  }, [serialized, items])

  return (
    <div className="space-y-1">
      <Input
        aria-label={label}
        className="ui-input mono h-9"
        placeholder={placeholder}
        value={draft}
        onChange={(e) => {
          const nextDraft = e.target.value
          setDraft(nextDraft)
          const parsed = parseArrayLineDraft(nextDraft, isIntArray)
          setInputError(parsed.error || '')
          onErrorChangeRef.current?.(parsed.error)
          if (!parsed.error) {
            lastEmittedRef.current = JSON.stringify(parsed.values)
            onChange(parsed.values)
          }
        }}
      />
      {inputError && <div className="text-[12px] text-[var(--console-error)]">{inputError}</div>}
    </div>
  )
}

function JsonObjectParamInput({
  label,
  value,
  onChange,
  onErrorChange,
}: {
  label: string
  value: unknown
  onChange: (next: Record<string, unknown> | undefined) => void
  onErrorChange?: (error: string | null) => void
}) {
  const serialized = useMemo(
    () => (value && typeof value === 'object' && !Array.isArray(value) ? JSON.stringify(value, null, 2) : ''),
    [value],
  )
  const [draft, setDraft] = useState(() => serialized)
  const [parseError, setParseError] = useState('')
  const lastEmittedRef = useRef<string>(serialized)
  const onErrorChangeRef = useRef(onErrorChange)
  onErrorChangeRef.current = onErrorChange

  const reportError = (next: string) => {
    setParseError(next)
    onErrorChangeRef.current?.(next || null)
  }

  useEffect(() => () => {
    onErrorChangeRef.current?.(null)
  }, [])

  useEffect(() => {
    if (serialized !== lastEmittedRef.current) {
      lastEmittedRef.current = serialized
      setDraft(serialized)
      reportError('')
    }
  }, [serialized])

  return (
    <div className="fm-param-json space-y-1">
      <JsonCodeEditor
        ariaLabel={label}
        value={draft}
        onChange={(raw) => {
          setDraft(raw)
          const trimmed = raw.trim()
          if (!trimmed) {
            reportError('')
            lastEmittedRef.current = ''
            onChange(undefined)
            return
          }
          try {
            const parsed = JSON.parse(trimmed)
            if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
              reportError('')
              lastEmittedRef.current = JSON.stringify(parsed, null, 2)
              onChange(parsed as Record<string, unknown>)
            } else {
              reportError('请输入 JSON 对象，例如 {"en0": ["10.0.0.1"]}')
            }
          } catch {
            reportError('JSON 格式不完整，补全后自动生效')
          }
        }}
      />
      {parseError && <div className="text-[12px] text-[var(--console-error)]">{parseError}</div>}
    </div>
  )
}

function ExtraParamValueEditor({
  fieldKey,
  schema,
  value,
  onChange,
  onErrorChange,
}: {
  fieldKey: string
  schema: JSONSchema
  value: unknown
  onChange: (next: unknown) => void
  onErrorChange?: (error: string | null) => void
}) {
  const ui = schema['x-ui']
  const label = ui?.label || fieldKey

  if (schema.type === 'boolean' || ui?.widget === 'switch') {
    return (
      <div className="flex h-9 items-center justify-between gap-2 rounded-[7px] border border-[var(--inbound-line-strong)] bg-[var(--inbound-field)] px-3">
        <span className="truncate text-[13px] text-muted-foreground">{value === true ? 'true' : 'false'}</span>
        <Switch aria-label={label} checked={value === true} onCheckedChange={(checked) => onChange(checked)} />
      </div>
    )
  }

  if (schema.type === 'array') {
    const isIntArray = schema.items?.type === 'integer' || schema.items?.type === 'number'
    const items = Array.isArray(value) ? value.map(String) : []
    if (ui?.widget === 'tags' || ui?.widget === 'multiselect') {
      return (
        <MultiSelect
          mode="tags"
          allowClear
          aria-label={label}
          placeholder={ui?.placeholder}
          value={items}
          onChange={(vals: string[]) => {
            if (isIntArray) {
              const valid = vals.every((item) => /^-?\d+$/.test(String(item).trim()) && Number.isSafeInteger(Number(item)))
              if (!valid) {
                onErrorChange?.(`${label} 仅支持整数`)
                return
              }
              onErrorChange?.(null)
              onChange(vals.map(Number))
            } else {
              onChange(vals)
            }
          }}
          options={(schema.items?.enum ?? [])
            .filter((opt) => opt !== '')
            .map((opt) => ({ value: String(opt), label: String(opt) }))}
        />
      )
    }
    return (
      <ArrayLineParamInput
        label={label}
        placeholder={ui?.placeholder}
        isIntArray={isIntArray}
        value={value}
        onChange={onChange}
        onErrorChange={onErrorChange}
      />
    )
  }

  if (schema.type === 'object' || ui?.widget === 'json') {
    return <JsonObjectParamInput label={label} value={value} onChange={onChange} onErrorChange={onErrorChange} />
  }

  if (schema.enum && schema.enum.length > 0) {
    const isNumEnum = schema.type === 'integer' || schema.type === 'number'
    return (
      <FormSelect<string | number>
        allowClear
        aria-label={label}
        placeholder={ui?.placeholder}
        value={value !== undefined && value !== '' ? (value as string | number) : undefined}
        onChange={(next) => onChange(next === undefined || next === '' ? undefined : next)}
        options={schema.enum
          .filter((opt) => opt !== '')
          .map((opt) => ({ value: isNumEnum ? Number(opt) : String(opt), label: String(opt) }))}
      />
    )
  }

  if (schema.type === 'integer' || schema.type === 'number') {
    return (
      <NumberInput
        aria-label={label}
        className="mono"
        min={schema.minimum}
        max={schema.maximum}
        precision={schema.type === 'integer' ? 0 : undefined}
        value={typeof value === 'number' ? value : undefined}
        onChange={(next) => onChange(next)}
      />
    )
  }

  return (
    <Input
      aria-label={label}
      className="ui-input mono h-9"
      placeholder={ui?.placeholder}
      value={typeof value === 'string' ? value : ''}
      onChange={(e) => onChange(e.target.value)}
    />
  )
}

// 动作类型选项（官方 sing-box 参数 + 中文释义）
const ACTION_OPTIONS = [
  { value: 'route', label: 'route · 路由分流' },
  { value: 'reject', label: 'reject · 拒绝连接' },
  { value: 'sniff', label: 'sniff · 协议嗅探' },
  { value: 'hijack-dns', label: 'hijack-dns · 劫持 DNS' },
  { value: 'resolve', label: 'resolve · 解析域名' },
  { value: 'route-options', label: 'route-options · 路由选项' },
]

const STANDARD_RULE_MATCH_KEYS = new Set([
  'action',
  'outbound',
  'no_drop',
  'auth_user',
  'inbound',
  'rule_set',
  'rule_set_ip_cidr_match_source',
  'domain',
  'domain_suffix',
  'domain_keyword',
  'domain_regex',
  'ip_cidr',
  'source_ip_cidr',
  'ip_is_private',
  'source_ip_is_private',
  'port',
  'port_range',
  'protocol',
  'network',
  'sniffer',
  'method',
  'server',
  'strategy',
  'timeout',
  'disable_cache',
  'disable_optimistic_cache',
  'rewrite_ttl',
  'client_subnet',
])

function cloneMatchExtra(m: Record<string, unknown> | undefined): Record<string, unknown> {
  if (!m) return {}
  const out: Record<string, unknown> = {}
  for (const [k, v] of Object.entries(m)) {
    if (STANDARD_RULE_MATCH_KEYS.has(k) || v === undefined || v === null) continue
    out[k] = structuredClone(v)
  }
  return out
}

function inferRuleAction(m: Record<string, unknown>, outbound?: string): string {
  const act = typeof m.action === 'string' ? m.action : ''
  if (act) return act
  if (outbound === 'block' || outbound === 'reject') return 'reject'
  if (outbound === 'sniff') return 'sniff'
  if (outbound === 'hijack-dns') return 'hijack-dns'
  if (outbound === 'resolve') return 'resolve'
  if (outbound === 'route-options') return 'route-options'
  return 'route'
}

type MatchField =
  | 'domain_suffix'
  | 'domain'
  | 'domain_keyword'
  | 'domain_regex'
  | 'rule_set'
  | 'ip_cidr'
  | 'source_ip_cidr'
  | 'source_ip_is_private'
  | 'port'
  | 'port_range'
  | 'ip_is_private'
  | 'inbound'
  | 'auth_user'
  | 'protocol'
  | 'network'

type ConditionRow = {
  id: string
  field: MatchField
  text: string
  list: string[]
  ruleSetSource: boolean
}

const MATCH_FIELD_OPTIONS: { value: MatchField; label: string }[] = [
  { value: 'rule_set', label: 'rule_set · 规则集' },
  { value: 'inbound', label: 'inbound · 入站节点' },
  { value: 'auth_user', label: 'auth_user · 指定用户' },
  { value: 'domain_suffix', label: 'domain_suffix · 域名后缀' },
  { value: 'domain', label: 'domain · 完整域名' },
  { value: 'ip_cidr', label: 'ip_cidr · 目标 IP 段' },
  { value: 'source_ip_cidr', label: 'source_ip_cidr · 来源 IP 段' },
  { value: 'source_ip_is_private', label: 'source_ip_is_private · 来源为私有 IP' },
  { value: 'domain_keyword', label: 'domain_keyword · 域名关键词' },
  { value: 'domain_regex', label: 'domain_regex · 域名正则' },
  { value: 'port', label: 'port · 目标端口' },
  { value: 'port_range', label: 'port_range · 端口范围' },
  { value: 'protocol', label: 'protocol · 应用协议' },
  { value: 'network', label: 'network · 传输协议 (TCP/UDP)' },
  { value: 'ip_is_private', label: 'ip_is_private · 私有 IP (局域网)' },
]

function emptyConditionRow(field: MatchField, id: string): ConditionRow {
  return { id, field, text: '', list: [], ruleSetSource: false }
}

function matchToConditionRows(match: RuleMatch, act: string, nextId: () => string): ConditionRow[] {
  const rows: ConditionRow[] = []
  if (match.domain_suffix?.length) rows.push({ ...emptyConditionRow('domain_suffix', nextId()), text: joinLines(match.domain_suffix) })
  if (match.domain?.length) rows.push({ ...emptyConditionRow('domain', nextId()), text: joinLines(match.domain) })
  if (match.domain_keyword?.length) rows.push({ ...emptyConditionRow('domain_keyword', nextId()), text: joinLines(match.domain_keyword) })
  if (match.domain_regex?.length) rows.push({ ...emptyConditionRow('domain_regex', nextId()), text: joinLines(match.domain_regex) })
  if (match.rule_set?.length) rows.push({ ...emptyConditionRow('rule_set', nextId()), list: [...match.rule_set], ruleSetSource: !!match.rule_set_ip_cidr_match_source })
  if (match.ip_cidr?.length) rows.push({ ...emptyConditionRow('ip_cidr', nextId()), text: joinLines(match.ip_cidr) })
  if (match.source_ip_cidr?.length) rows.push({ ...emptyConditionRow('source_ip_cidr', nextId()), text: joinLines(match.source_ip_cidr) })
  if (match.source_ip_is_private) rows.push(emptyConditionRow('source_ip_is_private', nextId()))
  if (match.port?.length) rows.push({ ...emptyConditionRow('port', nextId()), text: joinLines(match.port.map(String)) })
  if (match.port_range?.length) rows.push({ ...emptyConditionRow('port_range', nextId()), text: joinLines(match.port_range) })
  if (match.ip_is_private) rows.push(emptyConditionRow('ip_is_private', nextId()))
  if ((act === 'route' || act === 'reject' || act === 'resolve' || act === 'route-options') && match.inbound?.length) {
    rows.push({ ...emptyConditionRow('inbound', nextId()), list: [...match.inbound] })
  }
  if (match.auth_user?.length) rows.push({ ...emptyConditionRow('auth_user', nextId()), list: [...match.auth_user] })
  if (act !== 'sniff' && act !== 'hijack-dns' && match.protocol?.length) {
    rows.push({ ...emptyConditionRow('protocol', nextId()), list: [...match.protocol] })
  }
  const networks = normalizeStringList(match.network)
  if (networks.length) rows.push({ ...emptyConditionRow('network', nextId()), list: networks })
  return rows
}

const NON_MATCH_RULE_KEYS = new Set([
  'action',
  'method',
  'outbound',
  'sniffer',
  'strategy',
  'server',
  'timeout',
  'override_address',
  'override_port',
  'disable_cache',
  'rewrite_ttl',
  'client_subnet',
  'udp_disable_domain_unmapping',
  'udp_connect',
  'udp_timeout',
  'network_strategy',
  'fallback_network_type',
  'fallback_delay',
  'tls_fragment',
  'tls_fragment_fallback_delay',
  'tls_record_fragment',
  'tls_spoof',
  'tls_spoof_method',
  'no_drop',
  'disable_optimistic_cache',
  'invert',
  'rule_set_ip_cidr_match_source',
  'rule_set_ip_cidr_accept_empty',
])

function ruleMatchHasCondition(match: RuleMatch): boolean {
  for (const [k, v] of Object.entries(match)) {
    if (NON_MATCH_RULE_KEYS.has(k) || v === undefined || v === null || v === '' || v === false) continue
    if (Array.isArray(v) && v.length === 0) continue
    if (typeof v === 'object' && !Array.isArray(v) && Object.keys(v as Record<string, unknown>).length === 0) continue
    return true
  }
  return false
}

function summarizeRuleMatch(match: RuleMatch): string[] {
  const chips: string[] = []
  if (match.auth_user?.length) chips.push(`用户 ×${match.auth_user.length}`)
  if (match.inbound?.length) chips.push(`入站: ${match.inbound.join(', ')}`)
  if (match.rule_set?.length) chips.push(`规则集: ${match.rule_set.join(', ')}`)
  if (match.domain?.length) chips.push(`域名 ×${match.domain.length}`)
  if (match.domain_suffix?.length) chips.push(`后缀 ×${match.domain_suffix.length}`)
  if (match.domain_keyword?.length) chips.push(`关键词 ×${match.domain_keyword.length}`)
  if (match.domain_regex?.length) chips.push(`正则 ×${match.domain_regex.length}`)
  if (match.ip_cidr?.length) chips.push(`IP ×${match.ip_cidr.length}`)
  if (match.source_ip_cidr?.length) chips.push(`源 IP ×${match.source_ip_cidr.length}`)
  if (match.port?.length) chips.push(`端口: ${match.port.join(', ')}`)
  if (match.port_range?.length) chips.push(`端口段 ×${match.port_range.length}`)
  if (match.protocol?.length) chips.push(`协议: ${match.protocol.join(', ')}`)
  const networks = normalizeStringList(match.network)
  if (networks.length) chips.push(`传输: ${networks.join(', ')}`)
  if (match.ip_is_private) chips.push('私有 IP')
  if (match.source_ip_is_private) chips.push('来源私有 IP')
  for (const [k, v] of Object.entries(match)) {
    if (NON_MATCH_RULE_KEYS.has(k) || STANDARD_RULE_MATCH_KEYS.has(k)) continue
    if (v === undefined || v === null || v === '' || v === false) continue
    if (Array.isArray(v)) {
      if (v.length === 0) continue
      chips.push(`${k} ×${v.length}`)
    } else if (typeof v === 'object') {
      const count = Object.keys(v as Record<string, unknown>).length
      if (count === 0) continue
      chips.push(`${k} ×${count}`)
    } else {
      chips.push(`${k}: ${String(v)}`)
    }
  }
  return chips
}

function validateConditionRows(rows: ConditionRow[]): string | null {
  for (const row of rows) {
    if (row.field === 'port') {
      const ports = splitLines(row.text)
      if (ports.some((p) => !/^\d+$/.test(p) || Number(p) < 1 || Number(p) > 65535)) {
        return '目标端口必须是 1-65535 的整数'
      }
    }
    if (row.field === 'port_range') {
      const ranges = splitLines(row.text)
      const invalid = ranges.some((r) => {
        const m = /^(\d+):(\d+)$/.exec(r)
        if (!m) return true
        const start = Number(m[1])
        const end = Number(m[2])
        return start < 0 || end < 1 || start > 65535 || end > 65535 || start > end
      })
      if (invalid) {
        return '端口范围格式应为 start:end（0-65535 且起始不大于结束），例如 1000:2000'
      }
    }
  }
  return null
}

function ruleToFormValues(m: Record<string, unknown>, outbound?: string): FormVals {
  const act = inferRuleAction(m, outbound)
  const match = m as RuleMatch
  return {
    action: act,
    outbound: act === 'route' ? (outbound || undefined) : undefined,
    sniffer: match.sniffer || (act === 'sniff' ? match.protocol : undefined) || [],
    method: (match.method as string) || 'default',
    no_drop: match.no_drop === true,
    inbound: match.inbound || [],
    server: match.server || '',
    strategy: typeof m.strategy === 'string' ? m.strategy : undefined,
    timeout: act === 'sniff' && typeof m.timeout === 'string' ? m.timeout : undefined,
    resolve_timeout: act === 'resolve' && typeof m.timeout === 'string' ? m.timeout : undefined,
    disable_cache: match.disable_cache === true,
    disable_optimistic_cache: match.disable_optimistic_cache === true,
    rewrite_ttl: typeof match.rewrite_ttl === 'number' ? match.rewrite_ttl : undefined,
    client_subnet: typeof match.client_subnet === 'string' ? match.client_subnet : undefined,
  }
}

function buildRulePayload(
  v: Record<string, any>,
  rows: ConditionRow[],
  extraMatch: Record<string, unknown>,
  schemaProps: Record<string, JSONSchema>,
): { match: RuleMatch; outbound: string } {
  const act = String(v.action || 'route') as NonNullable<RuleMatch['action']>
  const match: RuleMatch = { action: act }
  if (act === 'reject' && v.method !== 'drop' && v.no_drop === true) {
    match.no_drop = true
  }
  if (act === 'resolve') {
    if (typeof v.resolve_timeout === 'string' && v.resolve_timeout.trim()) match.timeout = v.resolve_timeout.trim()
    if (v.disable_cache === true) match.disable_cache = true
    if (v.disable_optimistic_cache === true) match.disable_optimistic_cache = true
    if (typeof v.rewrite_ttl === 'number') match.rewrite_ttl = v.rewrite_ttl
    if (typeof v.client_subnet === 'string' && v.client_subnet.trim()) match.client_subnet = v.client_subnet.trim()
  }
  if (act === 'sniff' && typeof v.timeout === 'string' && v.timeout.trim()) {
    match.timeout = v.timeout.trim()
  }
  if ((act === 'sniff' || act === 'hijack-dns') && v.inbound?.length) {
    match.inbound = v.inbound
  }
  if (act === 'resolve' && typeof v.server === 'string' && v.server.trim()) {
    match.server = v.server.trim()
  }
  if (act === 'resolve' && typeof v.strategy === 'string' && v.strategy) {
    match.strategy = v.strategy
  }
  for (const row of rows) {
    if (row.field === 'auth_user' && row.list.length) match.auth_user = row.list
    else if (row.field === 'inbound' && row.list.length && act !== 'sniff' && act !== 'hijack-dns') match.inbound = row.list
    else if (row.field === 'rule_set' && row.list.length) {
      match.rule_set = row.list
      if (row.ruleSetSource) match.rule_set_ip_cidr_match_source = true
    } else if (row.field === 'protocol' && row.list.length && act !== 'hijack-dns') match.protocol = row.list
    else if (row.field === 'network' && row.list.length) match.network = row.list
    else if (row.field === 'ip_is_private') match.ip_is_private = true
    else if (row.field === 'source_ip_is_private') match.source_ip_is_private = true
    else if (row.field === 'domain') {
      const items = splitLines(row.text)
      if (items.length) match.domain = items
    } else if (row.field === 'domain_suffix') {
      const items = splitLines(row.text)
      if (items.length) match.domain_suffix = items
    } else if (row.field === 'domain_keyword') {
      const items = splitLines(row.text)
      if (items.length) match.domain_keyword = items
    } else if (row.field === 'domain_regex') {
      const items = splitLines(row.text)
      if (items.length) match.domain_regex = items
    } else if (row.field === 'ip_cidr') {
      const items = splitLines(row.text)
      if (items.length) match.ip_cidr = items
    } else if (row.field === 'source_ip_cidr') {
      const items = splitLines(row.text)
      if (items.length) match.source_ip_cidr = items
    } else if (row.field === 'port') {
      const ports = splitLines(row.text)
        .filter((x) => /^\d+$/.test(x))
        .map((x) => Number(x))
        .filter((n) => Number.isInteger(n) && n >= 1 && n <= 65535)
      if (ports.length) match.port = ports
    } else if (row.field === 'port_range') {
      const items = splitLines(row.text)
      if (items.length) match.port_range = items
    }
  }

  for (const [k, val] of Object.entries(extraMatch)) {
    if (STANDARD_RULE_MATCH_KEYS.has(k) || val === undefined || val === null || val === '' || val === false) continue
    if (Array.isArray(val) && val.length === 0) continue
    if (typeof val === 'object' && !Array.isArray(val) && Object.keys(val as Record<string, unknown>).length === 0) continue
    const prop = schemaProps[k]
    const allowedActions = prop?.['x-ui']?.actions
    if (allowedActions && !allowedActions.includes(act)) continue
    match[k] = structuredClone(val)
  }

  let targetOutbound = String(v.outbound || 'direct')
  if (act === 'sniff') {
    targetOutbound = 'sniff'
    if (v.sniffer?.length) match.sniffer = v.sniffer
  } else if (act === 'reject') {
    targetOutbound = 'block'
    match.method = v.method || 'default'
  } else if (act === 'hijack-dns') {
    targetOutbound = 'hijack-dns'
    match.protocol = ['dns']
  } else if (act === 'resolve') {
    targetOutbound = 'resolve'
  } else if (act === 'route-options') {
    targetOutbound = 'route-options'
  }
  return { match, outbound: targetOutbound }
}

function ruleToNativeJson(match: RuleMatch, outbound: string): Record<string, unknown> {
  const out: Record<string, unknown> = {}
  for (const [k, v] of Object.entries(match)) {
    if (v === undefined || v === null) continue
    out[k] = structuredClone(v)
  }
  normalizeParsedRuleNetwork(out)
  const act = String(match.action || 'route')
  if (act === 'route' && outbound) {
    out.outbound = outbound
  } else {
    delete out.outbound
  }
  if (!out.action) out.action = act
  return out
}

function nativeJsonToRulePayload(parsed: Record<string, unknown>): { match: RuleMatch; outbound: string } {
  const outboundRaw = typeof parsed.outbound === 'string' ? parsed.outbound : ''
  const act = inferRuleAction(parsed, outboundRaw) as NonNullable<RuleMatch['action']>
  const match: RuleMatch = { action: act }
  for (const [k, v] of Object.entries(parsed)) {
    if (k === 'outbound' || v === undefined || v === null) continue
    match[k] = structuredClone(v)
  }
  let targetOutbound = outboundRaw || 'direct'
  if (act === 'sniff') targetOutbound = 'sniff'
  else if (act === 'reject') targetOutbound = 'block'
  else if (act === 'hijack-dns') targetOutbound = 'hijack-dns'
  else if (act === 'resolve') targetOutbound = 'resolve'
  else if (act === 'route-options') targetOutbound = 'route-options'
  return { match, outbound: targetOutbound }
}

export function RuleForm({
  serverId,
  rule,
  outboundTags,
  inboundTags,
  users = [],
  usersError,
  onRetryUsers,
  ruleSets: assignedRuleSets,
  open,
  onClose,
  onSaved,
}: {
  serverId: number
  rule: RouteRule | null
  outboundTags: string[]
  inboundTags: string[]
  users?: { id: number; name: string; auth_user: string }[]
  usersError?: string | null
  onRetryUsers?: () => void
  ruleSets?: RuleSet[]
  open: boolean
  onClose: () => void
  onSaved: () => void
}) {
  const formUid = useId()
  const fid = (name: string) => `${formUid}-${name}`
  const [vals, setVals] = useState<FormVals>(() => ruleToFormValues((rule?.match || {}) as Record<string, unknown>, rule?.outbound))
  const [fieldErrors, setFieldErrors] = useState<Record<string, string>>({})
  const [submitting, setSubmitting] = useState(false)
  const [ruleSets, setRuleSets] = useState<RuleSet[]>(assignedRuleSets ?? [])
  const [ruleSetsError, setRuleSetsError] = useState<string | null>(null)
  const [ruleSetsRetry, setRuleSetsRetry] = useState(0)
  const [editorMode, setEditorMode] = useState<'form' | 'json'>('form')
  const [conditions, setConditions] = useState<ConditionRow[]>([])
  const [conditionError, setConditionError] = useState('')
  const [extraMatch, setExtraMatch] = useState<Record<string, unknown>>({})
  const [extraJsonErrors, setExtraJsonErrors] = useState<Record<string, string>>({})
  const [jsonText, setJsonText] = useState('')
  const [jsonError, setJsonError] = useState('')
  const [dirty, setDirty] = useState(false)
  const schemas = useSingboxSchemas(open)
  const submitLock = useRef(false)
  const submitSessionRef = useRef(0)
  const rowSeqRef = useRef(0)
  const nextRowId = () => `cond-${++rowSeqRef.current}`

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

  const action = (vals.action as string) || 'route'
  const rejectMethod = vals.method as string | undefined

  useEffect(() => {
    if (action === 'reject' && rejectMethod === 'drop' && vals.no_drop) {
      setVals((prev) => prev.no_drop ? { ...prev, no_drop: false } : prev)
    }
  }, [action, rejectMethod, vals.no_drop])

  const showConditions = true
  const requiresCondition = action === 'route' || action === 'reject'
  const availableFieldOptions = useMemo(
    () => MATCH_FIELD_OPTIONS.filter((opt) => {
      if ((action === 'sniff' || action === 'hijack-dns') && opt.value === 'inbound') return false
      if (action === 'hijack-dns' && opt.value === 'protocol') return false
      return true
    }),
    [action],
  )

  const schemaProps = useMemo(() => schemas.route_rule.properties ?? {}, [schemas.route_rule])
  const previewSummary = useMemo(() => {
    if (!showConditions) return []
    const built = buildRulePayload({ action }, conditions, extraMatch, schemaProps)
    return summarizeRuleMatch(built.match)
  }, [action, conditions, extraMatch, schemaProps, showConditions])
  const extraSchemaProps = useMemo(() => {
    const out: Record<string, JSONSchema> = {}
    for (const [key, schema] of Object.entries(schemaProps)) {
      if (STANDARD_RULE_MATCH_KEYS.has(key)) continue
      const actions = schema['x-ui']?.actions
      if (actions && !actions.includes(action)) continue
      out[key] = schema
    }
    return out
  }, [schemaProps, action])
  const extraParamKeys = useMemo(
    () => Object.keys(extraMatch).filter((key) => key in extraSchemaProps),
    [extraMatch, extraSchemaProps],
  )
  const extraParamOptions = useMemo(
    () => Object.entries(extraSchemaProps).map(([key, schema]) => ({
      value: key,
      label: schema['x-ui']?.label ? `${key} · ${schema['x-ui'].label}` : key,
    })),
    [extraSchemaProps],
  )
  const nextExtraKey = useMemo(
    () => extraParamOptions.find((option) => !(option.value in extraMatch))?.value,
    [extraParamOptions, extraMatch],
  )

  const addExtraParam = () => {
    if (!nextExtraKey) return
    const schema = extraSchemaProps[nextExtraKey]
    setExtraMatch((prev) => ({ ...prev, [nextExtraKey]: extraParamDefaultValue(schema) }))
  }

  const removeExtraParam = (key: string) => {
    setExtraMatch((prev) => {
      const next = { ...prev }
      delete next[key]
      return next
    })
    setExtraJsonErrors((prev) => {
      if (!(key in prev)) return prev
      const next = { ...prev }
      delete next[key]
      return next
    })
  }

  const setExtraParam = (key: string, value: unknown) => {
    setDirty(true)
    setExtraMatch((prev) => ({ ...prev, [key]: value }))
  }

  const setExtraJsonError = (key: string, err: string | null) => {
    setExtraJsonErrors((prev) => {
      if (!err) {
        if (!(key in prev)) return prev
        const next = { ...prev }
        delete next[key]
        return next
      }
      if (prev[key] === err) return prev
      return { ...prev, [key]: err }
    })
  }

  const usedFields = useMemo(() => new Set(conditions.map((c) => c.field)), [conditions])
  const nextAvailableField = availableFieldOptions.find((opt) => !usedFields.has(opt.value))?.value

  const addConditionRow = () => {
    if (!nextAvailableField) return
    setDirty(true)
    setConditionError('')
    setConditions((prev) => [...prev, emptyConditionRow(nextAvailableField, nextRowId())])
  }

  const updateConditionRow = (id: string, patch: Partial<ConditionRow>) => {
    setDirty(true)
    setConditionError('')
    setConditions((prev) => prev.map((row) => (row.id === id ? { ...row, ...patch } : row)))
  }

  const removeConditionRow = (id: string) => {
    setDirty(true)
    setConditionError('')
    setConditions((prev) => prev.filter((row) => row.id !== id))
  }

  useLayoutEffect(() => {
    submitSessionRef.current += 1
    submitLock.current = false
    setSubmitting(false)
    return () => { submitSessionRef.current += 1 }
  }, [open, serverId, rule?.id])

  useEffect(() => {
    if (!open) return
    const controller = new AbortController()
    setRuleSetsError(null)
    listSharedRuleSets(controller.signal)
      .then((rows) => { if (!controller.signal.aborted) setRuleSets(rows) })
      .catch((cause) => {
        if (!controller.signal.aborted && !isCanceledRequest(cause)) setRuleSetsError(errMsg(cause))
      })
    return () => controller.abort()
  }, [open, ruleSetsRetry])

  useEffect(() => {
    if (!open) return
    setFieldErrors({})
    setEditorMode('form')
    setJsonError('')
    setConditionError('')
    setExtraJsonErrors({})
    setDirty(false)
    if (rule) {
      const m = (rule.match || {}) as Record<string, unknown>
      const act = inferRuleAction(m, rule.outbound)
      setVals(ruleToFormValues(m, rule.outbound))
      setConditions(matchToConditionRows(m as RuleMatch, act, nextRowId))
      setExtraMatch(cloneMatchExtra(m))
      setJsonText(JSON.stringify(ruleToNativeJson(rule.match || {}, rule.outbound), null, 2))
    } else {
      setVals(ruleToFormValues({}, undefined))
      setConditions([emptyConditionRow('domain_suffix', nextRowId())])
      setExtraMatch({})
      setJsonText('')
    }
  }, [open, rule])

  const switchEditorMode = (nextMode: string) => {
    if (nextMode !== 'form' && nextMode !== 'json') return
    if (nextMode === editorMode) return
    setJsonError('')
    setConditionError('')
    if (nextMode === 'json') {
      const condErr = validateConditionRows(conditions)
      if (condErr) {
        setConditionError(condErr)
        return
      }
      const { match, outbound } = buildRulePayload(vals, conditions, extraMatch, schemaProps)
      setJsonText(JSON.stringify(ruleToNativeJson(match, outbound), null, 2))
      setEditorMode('json')
      return
    }
    try {
      const parsed = JSON.parse(jsonText || '{}') as Record<string, unknown>
      if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
        setJsonError('配置必须是 JSON 对象')
        return
      }
      normalizeParsedRuleNetwork(parsed)
      const schemaErr = validateObjectBySchema(schemas.route_rule, parsed)
      if (schemaErr) {
        setJsonError(schemaErr)
        return
      }
      const outboundStr = typeof parsed.outbound === 'string' ? parsed.outbound : undefined
      const act = inferRuleAction(parsed, outboundStr)
      setVals(ruleToFormValues(parsed, outboundStr))
      setFieldErrors({})
      setConditions(matchToConditionRows(parsed as RuleMatch, act, nextRowId))
      setExtraMatch(cloneMatchExtra(parsed))
      setExtraJsonErrors({})
      setEditorMode('form')
    } catch (err) {
      setJsonError(err instanceof Error ? `JSON 解析失败: ${err.message}` : 'JSON 格式错误')
    }
  }

  const validateRuleForm = (v: FormVals): Record<string, string> => {
    const errs: Record<string, string> = {}
    const act = String(v.action || '')
    if (!act) errs.action = '请选择规则动作'
    if (act === 'route' && !v.outbound) errs.outbound = '请选择目标出站'
    if (act === 'sniff' && v.timeout) {
      const err = validateGoDuration(v.timeout)
      if (err) errs.timeout = err
    }
    if (act === 'resolve' && v.resolve_timeout) {
      const err = validateGoDuration(v.resolve_timeout)
      if (err) errs.resolve_timeout = err
    }
    return errs
  }

  const submit = async () => {
    if (!open || submitLock.current) return
    submitLock.current = true
    const session = submitSessionRef.current
    setSubmitting(true)
    try {
      let match: RuleMatch
      let targetOutbound: string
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
        normalizeParsedRuleNetwork(parsed)
        const schemaErr = validateObjectBySchema(schemas.route_rule, parsed)
        if (schemaErr) {
          setJsonError(schemaErr)
          return
        }
        const built = nativeJsonToRulePayload(parsed)
        const act = built.match.action || 'route'
        if (act === 'route' && (typeof parsed.outbound !== 'string' || !parsed.outbound.trim())) {
          setJsonError('路由规则必须指定目标出站 outbound')
          return
        }
        if ((act === 'route' || act === 'reject') && !ruleMatchHasCondition(built.match)) {
          setJsonError(act === 'route' ? '路由规则至少需要一个匹配条件，如需兜底请修改默认出站' : '拒绝规则至少需要一个匹配条件')
          return
        }
        match = built.match
        targetOutbound = built.outbound
      } else {
        setConditionError('')
        const errs = validateRuleForm(vals)
        setFieldErrors(errs)
        const firstErrKey = Object.keys(errs)[0]
        if (firstErrKey) {
          document.querySelectorAll<HTMLDetailsElement>('details.fm-group').forEach((group) => { group.open = true })
          document.getElementById(fid(firstErrKey))?.scrollIntoView({ block: 'center', behavior: 'smooth' })
          return
        }
        const invalidJsonEntry = Object.entries(extraJsonErrors).find(([key]) => key in extraSchemaProps)
        if (invalidJsonEntry) {
          setConditionError(`参数 ${invalidJsonEntry[0]}：${invalidJsonEntry[1]}`)
          return
        }
        if (showConditions) {
          const condErr = validateConditionRows(conditions)
          if (condErr) {
            setConditionError(condErr)
            return
          }
        }
        if (session !== submitSessionRef.current) return
        const built = buildRulePayload(vals, conditions, extraMatch, schemaProps)
        const act = built.match.action || 'route'
        if ((act === 'route' || act === 'reject') && !ruleMatchHasCondition(built.match)) {
          setConditionError(act === 'route' ? '路由规则至少需要一个匹配条件，如需兜底请修改默认出站' : '拒绝规则至少需要一个匹配条件')
          return
        }
        const nativeRule = ruleToNativeJson(built.match, built.outbound)
        const schemaErr = validateObjectBySchema(schemas.route_rule, nativeRule)
        if (schemaErr) {
          setConditionError(schemaErr)
          return
        }
        match = built.match
        targetOutbound = built.outbound
      }

      // 备注与启用不再在表单里编辑：保留已有值，新建规则默认启用。
      const body = { match, outbound: targetOutbound, enabled: rule ? rule.enabled : true, remark: rule?.remark || '', sort: rule?.sort }
      const editing = rule
      const saved = await applyWithToast(`rule-${editing ? editing.id : 'new'}`, () =>
        editing ? updateRule(serverId, editing.id, body) : createRule(serverId, body),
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

  const renderConditionValue = (row: ConditionRow) => {
    if (row.field === 'auth_user') {
      return (
        <MultiSelect
          mode="multiple"
          allowClear
          aria-label="用户"
          value={row.list}
          onChange={(list: string[]) => updateConditionRow(row.id, { list })}
          options={users.map((user) => ({ value: user.auth_user, label: user.name }))}
        />
      )
    }
    if (row.field === 'inbound') {
      return (
        <MultiSelect
          mode="multiple"
          allowClear
          aria-label="入站来源"
          value={row.list}
          onChange={(list: string[]) => updateConditionRow(row.id, { list })}
          options={inboundTags.map((t) => ({ value: t, label: t }))}
        />
      )
    }
    if (row.field === 'rule_set') {
      return (
        <div className="space-y-1.5">
          <MultiSelect
            mode="multiple"
            allowClear
            aria-label="规则集"
            value={row.list}
            onChange={(list: string[]) => updateConditionRow(row.id, { list })}
            options={(ruleSets || []).map((rs) => ({ label: rs.tag, value: rs.tag }))}
          />
          <div className="flex items-center justify-between gap-2 pt-0.5">
            <span className="text-xs text-muted-foreground">规则集 IP 方向</span>
            <Segmented
              aria-label="规则集 IP 匹配方向"
              value={row.ruleSetSource ? 'source' : 'target'}
              onChange={(val) => updateConditionRow(row.id, { ruleSetSource: val === 'source' })}
              options={[
                { value: 'target', label: '目标 IP' },
                { value: 'source', label: '来源 IP' },
              ]}
            />
          </div>
        </div>
      )
    }
    if (row.field === 'protocol') {
      return (
        <MultiSelect
          mode="tags"
          allowClear
          aria-label="应用协议"
          value={row.list}
          onChange={(list: string[]) => updateConditionRow(row.id, { list })}
          options={[
            { value: 'dns', label: 'DNS' },
            { value: 'http', label: 'HTTP' },
            { value: 'tls', label: 'TLS' },
            { value: 'quic', label: 'QUIC' },
            { value: 'bittorrent', label: 'BitTorrent' },
            { value: 'stun', label: 'STUN' },
          ]}
        />
      )
    }
    if (row.field === 'network') {
      return (
        <MultiSelect
          mode="multiple"
          allowClear
          aria-label="网络类型"
          value={row.list}
          onChange={(list: string[]) => updateConditionRow(row.id, { list })}
          options={[
            { value: 'tcp', label: 'TCP' },
            { value: 'udp', label: 'UDP' },
            { value: 'icmp', label: 'ICMP' },
          ]}
        />
      )
    }
    if (row.field === 'ip_is_private' || row.field === 'source_ip_is_private') {
      return (
        <div className="flex h-9 items-center rounded-[7px] border border-[var(--inbound-line-strong)] bg-[var(--inbound-field)] px-3 text-[13px] text-muted-foreground">
          true · 匹配私有 / 局域网 IP
        </div>
      )
    }
    const label = MATCH_FIELD_OPTIONS.find((opt) => opt.value === row.field)?.label || row.field
    const placeholderMap: Partial<Record<MatchField, string>> = {
      domain_suffix: 'openai.com, anthropic.com',
      domain: 'api.openai.com',
      domain_keyword: 'google',
      domain_regex: '^api\\..*',
      ip_cidr: '10.0.0.0/8',
      source_ip_cidr: '192.168.1.0/24',
      port: '80, 443',
      port_range: '1000:2000',
    }
    return (
      <Input
        aria-label={label}
        value={row.text}
        placeholder={placeholderMap[row.field]}
        onChange={(e) => updateConditionRow(row.id, { text: e.target.value })}
        className="ui-input mono h-9"
      />
    )
  }

  return (
    <Dialog open={open} onOpenChange={(next) => { if (!next && !submitting) onClose() }}>
      <DialogContent
        className="ui-modal fm-modal inbound-compact rule-editor flex max-h-[88dvh] flex-col gap-0 p-0 sm:max-w-[680px]"
        showCloseButton={!submitting}
        aria-describedby={undefined}
        onEscapeKeyDown={(e) => { if (submitting) e.preventDefault() }}
        onPointerDownOutside={(e) => { if (submitting || dirty) e.preventDefault() }}
      >
        <header className="ui-modal-header">
          <DialogTitle className="ui-modal-title">
            <span className="inbound-compact-heading">{rule ? '编辑路由规则' : '新增路由规则'}</span>
          </DialogTitle>
        </header>
        <div className="ui-modal-body overflow-y-auto">
          <fieldset disabled={submitting} aria-busy={submitting} className="inbound-compact-fieldset">
            <div className="mb-3 flex items-center justify-between gap-3">
              <EditorModeToggle
                ariaLabel="规则编辑模式"
                value={editorMode}
                onChange={switchEditorMode}
                disabled={submitting}
              />
            </div>
            {editorMode === 'json' ? (
              <div className="space-y-3">
                {jsonError && <Alert variant="destructive">{jsonError}</Alert>}
                <JsonCodeEditor
                  ariaLabel="rule.json"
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
                <FormGroup title="基本" panel="inbound">
                  <FormFieldItem id={fid('action')} label="动作" required error={fieldErrors.action}>
                    <FormSelect
                      id={fid('action')}
                      aria-label="规则动作"
                      value={action}
                      options={ACTION_OPTIONS}
                      onChange={(v) => {
                        const nextAct = v ?? 'route'
                        if (nextAct === 'sniff' || nextAct === 'hijack-dns') {
                          const inboundRow = conditions.find((row) => row.field === 'inbound')
                          if (inboundRow && inboundRow.list.length > 0 && !(Array.isArray(vals.inbound) && vals.inbound.length > 0)) {
                            setVals((prev) => ({ ...prev, action: nextAct, inbound: inboundRow.list }))
                            setDirty(true)
                          } else {
                            setField('action', nextAct)
                          }
                          setConditions((prev) => prev.filter((row) =>
                            row.field !== 'inbound' && !(nextAct === 'hijack-dns' && row.field === 'protocol'),
                          ))
                        } else {
                          setField('action', nextAct)
                        }
                      }}
                    />
                  </FormFieldItem>
                  {action === 'route' && (
                    <FormFieldItem id={fid('outbound')} label="目标出站" required error={fieldErrors.outbound}>
                      <FormSelect
                        id={fid('outbound')}
                        allowClear
                        aria-label="目标出站"
                        value={vals.outbound}
                        options={[
                          { value: 'direct', label: 'direct' },
                          ...outboundTags.filter((t) => t !== 'direct').map((t) => ({ value: t, label: t })),
                        ]}
                        onChange={(v) => setField('outbound', v)}
                      />
                    </FormFieldItem>
                  )}
                  {action === 'reject' && (
                    <>
                      <FormFieldItem id={fid('method')} label="拒绝方式">
                        <FormSelect
                          id={fid('method')}
                          aria-label="拒绝方式"
                          value={vals.method ?? 'default'}
                          options={[
                            { value: 'default', label: 'default · 拒绝响应' },
                            { value: 'drop', label: 'drop · 静默丢弃' },
                            { value: 'reply', label: 'reply · ICMP Echo 回复' },
                          ]}
                          onChange={(v) => setField('method', v ?? 'default')}
                        />
                      </FormFieldItem>
                      <SwitchFieldRow
                        id={fid('no_drop')}
                        label="禁用自动降级"
                        ariaLabel="禁用自动降级"
                        checked={!!vals.no_drop}
                        disabled={rejectMethod === 'drop'}
                        onCheckedChange={(checked) => setField('no_drop', checked)}
                      />
                    </>
                  )}
                  {action === 'sniff' && (
                    <>
                      <FormFieldItem id={fid('sniffer')} label="嗅探协议">
                        <MultiSelect
                          id={fid('sniffer')}
                          mode="multiple"
                          allowClear
                          aria-label="嗅探协议"
                          value={vals.sniffer ?? []}
                          options={[
                            { value: 'tls', label: 'TLS' },
                            { value: 'http', label: 'HTTP' },
                            { value: 'quic', label: 'QUIC' },
                            { value: 'dns', label: 'DNS' },
                            { value: 'stun', label: 'STUN' },
                            { value: 'bittorrent', label: 'BitTorrent' },
                            { value: 'dtls', label: 'DTLS' },
                            { value: 'ssh', label: 'SSH' },
                            { value: 'rdp', label: 'RDP' },
                            { value: 'ntp', label: 'NTP' },
                          ]}
                          onChange={(list) => setField('sniffer', list)}
                        />
                      </FormFieldItem>
                      <FormFieldItem id={fid('timeout')} label="嗅探超时" error={fieldErrors.timeout}>
                        <Input
                          id={fid('timeout')}
                          aria-label="嗅探超时"
                          className="ui-input mono h-9"
                          placeholder="300ms"
                          value={vals.timeout ?? ''}
                          onChange={(e) => setField('timeout', e.target.value)}
                        />
                      </FormFieldItem>
                    </>
                  )}
                  {action === 'resolve' && (
                    <>
                      <FormFieldItem id={fid('strategy')} label="strategy · 解析策略">
                        <FormSelect
                          id={fid('strategy')}
                          allowClear
                          aria-label="解析策略"
                          value={vals.strategy}
                          options={[
                            { value: 'prefer_ipv4', label: 'prefer_ipv4 · 优先 IPv4' },
                            { value: 'prefer_ipv6', label: 'prefer_ipv6 · 优先 IPv6' },
                            { value: 'ipv4_only', label: 'ipv4_only · 仅 IPv4' },
                            { value: 'ipv6_only', label: 'ipv6_only · 仅 IPv6' },
                          ]}
                          onChange={(v) => setField('strategy', v)}
                        />
                      </FormFieldItem>
                      <FormFieldItem id={fid('server')} label="server · DNS 服务器">
                        <Input
                          id={fid('server')}
                          aria-label="DNS 服务器"
                          className="ui-input mono h-9"
                          value={vals.server ?? ''}
                          onChange={(e) => setField('server', e.target.value)}
                        />
                      </FormFieldItem>
                      <FormFieldItem id={fid('resolve_timeout')} label="解析超时" error={fieldErrors.resolve_timeout}>
                        <Input
                          id={fid('resolve_timeout')}
                          aria-label="解析超时"
                          className="ui-input mono h-9"
                          placeholder="10s"
                          value={vals.resolve_timeout ?? ''}
                          onChange={(e) => setField('resolve_timeout', e.target.value)}
                        />
                      </FormFieldItem>
                      <SwitchFieldRow
                        id={fid('disable_cache')}
                        label="禁用 DNS 缓存"
                        ariaLabel="禁用 DNS 缓存"
                        checked={!!vals.disable_cache}
                        onCheckedChange={(checked) => setField('disable_cache', checked)}
                      />
                      <SwitchFieldRow
                        id={fid('disable_optimistic_cache')}
                        label="禁用乐观缓存"
                        ariaLabel="禁用乐观缓存"
                        checked={!!vals.disable_optimistic_cache}
                        onCheckedChange={(checked) => setField('disable_optimistic_cache', checked)}
                      />
                      <FormFieldItem id={fid('rewrite_ttl')} label="重写 TTL">
                        <NumberInput
                          id={fid('rewrite_ttl')}
                          aria-label="重写 TTL"
                          min={0}
                          precision={0}
                          className="mono"
                          value={vals.rewrite_ttl}
                          onChange={(v) => setField('rewrite_ttl', v)}
                        />
                      </FormFieldItem>
                      <FormFieldItem id={fid('client_subnet')} label="客户端子网">
                        <Input
                          id={fid('client_subnet')}
                          aria-label="客户端子网"
                          className="ui-input mono h-9"
                          placeholder="1.1.1.0/24"
                          value={vals.client_subnet ?? ''}
                          onChange={(e) => setField('client_subnet', e.target.value)}
                        />
                      </FormFieldItem>
                    </>
                  )}
                  {(action === 'sniff' || action === 'hijack-dns') && (
                    <FormFieldItem id={fid('inbound')} label="限定入站">
                      <MultiSelect
                        id={fid('inbound')}
                        mode="multiple"
                        allowClear
                        aria-label="限定入站"
                        value={vals.inbound ?? []}
                        options={inboundTags.map((t) => ({ value: t, label: t }))}
                        onChange={(list) => setField('inbound', list)}
                      />
                    </FormFieldItem>
                  )}
                </FormGroup>

                {showConditions && (
                  <FormGroup
                    title="匹配条件"
                    panel="inbound"
                    extra={nextAvailableField ? (
                      <Button type="button" size="sm" variant="ghost" className="h-7 gap-1 px-2 text-xs" onClick={addConditionRow}>
                        <Plus className="size-3.5" />
                        添加条件
                      </Button>
                    ) : undefined}
                  >
                    <div className="fm-full space-y-2.5 pb-1">
                      {conditionError && <Alert variant="destructive">{conditionError}</Alert>}
                      {ruleSetsError && (
                        <Alert
                          variant="warning"
                          action={<Button type="button" size="sm" variant="ghost" className="h-7 px-2 text-xs" onClick={() => setRuleSetsRetry((v) => v + 1)}>重试</Button>}
                        >
                          {`规则集加载失败：${ruleSetsError}`}
                        </Alert>
                      )}
                      {usersError && (
                        <Alert
                          variant="warning"
                          action={onRetryUsers ? <Button type="button" size="sm" variant="ghost" className="h-7 px-2 text-xs" onClick={onRetryUsers}>重试</Button> : undefined}
                        >
                          {`可选用户加载失败：${usersError}`}
                        </Alert>
                      )}
                      {conditions.length === 0 ? (
                        <div className="rounded-[7px] border border-dashed border-[var(--inbound-line-strong)] px-3 py-2.5 text-[13px] text-muted-foreground">
                          {requiresCondition ? '请至少添加一个匹配条件（如需兜底请修改服务器默认出站）' : '未设置条件，将作用于全部流量'}
                        </div>
                      ) : (
                        conditions.map((row) => (
                          <div key={row.id} className="fm-param-row">
                            <div>
                              <FormSelect<MatchField>
                                aria-label="条件字段"
                                value={row.field}
                                onChange={(nextField) => {
                                  if (!nextField) return
                                  updateConditionRow(row.id, {
                                    field: nextField,
                                    text: '',
                                    list: [],
                                    ruleSetSource: false,
                                  })
                                }}
                                options={availableFieldOptions.map((opt) => ({
                                  ...opt,
                                  disabled: opt.value !== row.field && usedFields.has(opt.value),
                                }))}
                              />
                            </div>
                            <div className="fm-param-value">
                              {renderConditionValue(row)}
                              <Button
                                type="button"
                                variant="ghost"
                                size="icon-xs"
                                aria-label={`移除${row.field}`}
                                className="fm-param-remove h-6 w-6 px-0 text-muted-foreground hover:text-foreground"
                                onClick={() => removeConditionRow(row.id)}
                              >
                                <X className="size-4" />
                              </Button>
                            </div>
                          </div>
                        ))
                      )}
                      {previewSummary.length > 0 && (
                        <div className="flex flex-wrap items-center gap-1.5 rounded-[7px] border border-[var(--inbound-line)] bg-muted/30 px-3 py-2 text-[12px] text-muted-foreground">
                          <span className="font-medium text-foreground">匹配摘要：</span>
                          {previewSummary.map((chip) => (
                            <span key={chip} className="rounded border border-[var(--inbound-line)] bg-background px-1.5 py-0.5 text-foreground">
                              {chip}
                            </span>
                          ))}
                        </div>
                      )}
                    </div>
                  </FormGroup>
                )}

                {(extraParamKeys.length > 0 || (action !== 'sniff' && action !== 'hijack-dns' && nextExtraKey)) && (
                  <FormGroup
                    title="其他参数"
                    panel="inbound"
                    extra={nextExtraKey ? (
                      <Button type="button" size="sm" variant="ghost" className="h-7 gap-1 px-2 text-xs" onClick={addExtraParam}>
                        <Plus className="size-3.5" />
                        添加参数
                      </Button>
                    ) : undefined}
                  >
                    {!showConditions && conditionError && <div className="fm-full"><Alert variant="destructive">{conditionError}</Alert></div>}
                    {extraParamKeys.length === 0 ? (
                      <div className="fm-full rounded-[7px] border border-dashed border-[var(--inbound-line-strong)] px-3 py-2.5 text-[13px] text-muted-foreground">
                        未设置其他参数
                      </div>
                    ) : (
                      extraParamKeys.map((key) => {
                        const schema = extraSchemaProps[key]
                        if (!schema) return null
                        const fieldKey = `extra-${key}`
                        return (
                          <div key={key} className="fm-full fm-param-row">
                            <div>
                              <FormSelect
                                aria-label="参数名"
                                value={key}
                                options={extraParamOptions.map((opt) => ({
                                  ...opt,
                                  disabled: opt.value !== key && opt.value in extraMatch,
                                }))}
                                onChange={(nextKey) => {
                                  if (!nextKey || nextKey === key || nextKey in extraMatch) return
                                  const nextSchema = extraSchemaProps[nextKey]
                                  setExtraJsonError(key, null)
                                  setExtraMatch((prev) => {
                                    const next: Record<string, unknown> = {}
                                    for (const [k, v] of Object.entries(prev)) {
                                      if (k === key) {
                                        next[nextKey] = nextSchema ? extraParamDefaultValue(nextSchema) : ''
                                      } else {
                                        next[k] = v
                                      }
                                    }
                                    return next
                                  })
                                }}
                              />
                            </div>
                            <div className="fm-param-value">
                              <ExtraParamValueEditor
                                fieldKey={fieldKey}
                                schema={schema}
                                value={extraMatch[key]}
                                onChange={(next) => setExtraParam(key, next)}
                                onErrorChange={(err) => setExtraJsonError(key, err)}
                              />
                              <Button
                                type="button"
                                variant="ghost"
                                size="icon-xs"
                                aria-label={`移除${key}`}
                                className="fm-param-remove h-6 w-6 px-0 text-muted-foreground hover:text-foreground"
                                onClick={() => removeExtraParam(key)}
                              >
                                <X className="size-4" />
                              </Button>
                            </div>
                          </div>
                        )
                      })
                    )}
                  </FormGroup>
                )}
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
