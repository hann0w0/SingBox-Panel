import { useCallback, useEffect, useId, useMemo, useRef, useState } from 'react'
import type { ReactNode } from 'react'
import { Popover as PopoverPrimitive } from 'radix-ui'
import {
  Check,
  ChevronDown,
  ChevronUp,
  Copy,
  Eye,
  EyeOff,
  Link2,
  Pencil,
  Plus,
  RotateCw,
  Trash2,
  X,
} from 'lucide-react'
import { PageHeader, Status, StatusDetail } from '../../../components/PageShell'
import { RegionFlag, regionCodeFromFlag, removeRegionFlag } from '../../../components/RegionFlag'
import { RequestState } from '../../../components/RequestState'
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from '../../../components/ui/alert-dialog'
import { Button } from '../../../components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '../../../components/ui/dialog'
import { Field, FieldGroup, FieldLabel, FieldLegend, FieldSet } from '@/components/ui/field'
import { Input } from '../../../components/ui/input'
import { Label } from '../../../components/ui/label'
import { Popover, PopoverContent, PopoverTrigger } from '../../../components/ui/popover'
import { SimpleSelect } from '../../../components/ui/simple-select'
import { Switch } from '../../../components/ui/switch'
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '../../../components/ui/table'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { Textarea } from '../../../components/ui/textarea'
import { message } from '../../../components/ui/toast'
import {
  batchSetCustomNodeGroup,
  createCustomNode,
  createCustomNodeSubscription,
  deleteCustomNode,
  deleteCustomNodeSubscription,
  errMsg,
  listCustomNodeSubscriptions,
  syncCustomNodeSubscription,
  updateCustomNode,
  updateCustomNodeSubscription,
} from '../../../lib/api'
import type { CustomNode, CustomNodeSubscription, NameRewriteRule } from '../../../lib/api'
import { buildCustomNodeParams } from '../../../lib/customNodeForm'
import { formatHostPort } from '../../../lib/nodeAddress'
import { EXTERNAL_NODE_PROTOCOL_TYPES, toProtocolOptions } from '../../../lib/protocols'
import { formatDateTime, formatMonthDayHM } from '../../../lib/time'
import { cn, copyToClipboard, SHADOWSOCKS_METHODS } from '../../../lib/util'
import { FormGroup } from '../servers/InboundForm'
import '../../../styles/forms.css'
import '../../../styles/inbound-editor.css'
import {
  HAS_AUTH,
  HAS_BANDWIDTH,
  HAS_PASSWORD,
  HAS_TLS,
  HAS_TRANSPORT,
  HAS_UUID,
  MAX_VISIBLE_SUBSCRIPTIONS,
  SUBSCRIPTION_TABLE_SCROLL_HEIGHT,
  TLS_REALITY,
  nodeTypeLabel,
  protocolOf,
} from './nodeLabels'

const EMPTY_SENTINEL = '__empty__'
const ALL_GROUPS_SENTINEL = '__all__'

function useIsMd() {
  const [isMd, setIsMd] = useState(() => window.innerWidth >= 768)
  useEffect(() => {
    const update = () => setIsMd(window.innerWidth >= 768)
    window.addEventListener('resize', update)
    return () => window.removeEventListener('resize', update)
  }, [])
  return isMd
}

function hasPreviewValue(value: unknown): boolean {
  if (typeof value === 'boolean') return value
  if (typeof value === 'number') return value !== 0
  if (typeof value === 'string') return value.trim() !== '' && !['false', '0', 'off', 'none'].includes(value.trim().toLowerCase())
  return value != null
}

const detailParamLabels: Record<string, string> = {
  uuid: 'UUID', password: '密码', username: '用户名', psk: 'PSK', method: '加密方式',
  flow: 'Flow', tls: '安全', sni: 'SNI', pbk: 'PublicKey', sid: 'ShortID',
  fingerprint: '指纹', insecure: '跳过证书验证', transport: '传输', network: '网络',
  path: 'Path', host: 'Host', alpn: 'ALPN', congestion_control: '拥塞控制',
  udp_relay_mode: 'UDP Relay', udp_over_stream: 'UDP over Stream', ss_plugin: 'Plugin',
  obfs: '混淆', obfs_password: '混淆密码', up_mbps: '上行 Mbps', down_mbps: '下行 Mbps',
  version: '版本', obfs_mode: '混淆模式', mode: '模式', security: '加密', alter_id: 'AlterId',
  http_path: 'HTTP Path', http_headers: 'HTTP Headers',
}

function nodeDisplayName(node: CustomNode) {
  const code = node.detail?.region || regionCodeFromFlag(node.name)
  const name = removeRegionFlag(node.name) || '未命名'
  return (
    <span className="custom-node-name">
      {code ? <RegionFlag code={code} fallback={false} /> : null}
      <span>{name}</span>
    </span>
  )
}

function detailValue(value: unknown): string {
  if (typeof value === 'boolean') return value ? 'true' : 'false'
  if (value == null) return ''
  if (typeof value === 'object') return JSON.stringify(value)
  return String(value)
}

const SENSITIVE_DETAIL_KEYS = new Set([
  'uuid', '密码', 'obfs密码', 'psk', '认证', '公钥', '私钥',
  'publickey', 'privatekey', 'shortid', 'obfs',
  'password', 'obfspassword', 'presharedkey', 'auth', 'authstr', 'token', 'secret',
])
const isSensitiveDetailKey = (key: string) =>
  SENSITIVE_DETAIL_KEYS.has(key.trim().toLowerCase().replace(/[\s_-]+/g, ''))
const maskSecretValue = (val: string) => (val ? '••••••••' : '—')
const maskNodeURI = (uri: string, protocol?: string) => {
  const schemeMatch = uri.match(/^([a-z][a-z0-9+.-]*):\/\//i)
  const scheme = schemeMatch?.[1] || protocol?.trim()
  return scheme ? `${scheme}://••••••••` : '••••••••'
}

function CopyableText({
  children,
  copyText,
  className,
}: {
  children: ReactNode
  copyText: string
  className?: string
}) {
  const [copied, setCopied] = useState(false)
  const timer = useRef<ReturnType<typeof setTimeout> | null>(null)
  useEffect(() => () => { if (timer.current) clearTimeout(timer.current) }, [])
  return (
    <span className={cn('ui-typography', className)}>
      {children}
      <button
        type="button"
        className={cn('ui-copy ui-typography-copy', copied && 'ui-typography-copy-success')}
        aria-label={copied ? '已复制' : '复制'}
        onClick={() => {
          copyToClipboard(copyText)
            .then(() => {
              setCopied(true)
              if (timer.current) clearTimeout(timer.current)
              timer.current = setTimeout(() => setCopied(false), 1500)
            })
            .catch(() => message.error('复制失败，请手动选择文本复制'))
        }}
      >
        {copied ? <Check size={14} /> : <Copy size={14} />}
      </button>
    </span>
  )
}

function PasswordInput({
  id,
  value,
  onChange,
  autoComplete,
  ariaInvalid,
}: {
  id?: string
  value: string
  onChange: (value: string) => void
  autoComplete?: string
  ariaInvalid?: boolean
}) {
  const [visible, setVisible] = useState(false)
  return (
    <span className="ui-input-affix-wrapper h-[34px]">
      <Input
        id={id}
        type={visible ? 'text' : 'password'}
        autoComplete={autoComplete}
        aria-invalid={ariaInvalid}
        className="ui-input h-auto border-0 bg-transparent shadow-none focus-visible:ring-0"
        value={value}
        onChange={(e) => onChange(e.target.value)}
      />
      <button
        type="button"
        className="ui-input-clear"
        aria-label={visible ? '隐藏密码' : '显示密码'}
        onClick={() => setVisible((v) => !v)}
      >
        {visible ? <EyeOff size={15} /> : <Eye size={15} />}
      </button>
    </span>
  )
}

function GroupAutoComplete({
  id,
  value,
  onChange,
  options,
  placeholder,
  autoFocus,
  openOnFocus,
  ariaLabel,
}: {
  id?: string
  value: string
  onChange: (value: string) => void
  options: { value: string; label: string }[]
  placeholder?: string
  autoFocus?: boolean
  openOnFocus?: boolean
  ariaLabel?: string
}) {
  const [open, setOpen] = useState(false)
  const [activeOption, setActiveOption] = useState(-1)
  const inputRef = useRef<HTMLInputElement | null>(null)
  const listId = useId()
  const filtered = useMemo(
    () => options.filter((o) => o.value.toLowerCase().includes(value.toLowerCase())).slice(0, 80),
    [options, value],
  )
  useEffect(() => setActiveOption(-1), [value])
  useEffect(() => { if (!open) setActiveOption(-1) }, [open])
  useEffect(() => {
    if (activeOption >= 0) {
      document.getElementById(`${listId}-${activeOption}`)?.scrollIntoView({ block: 'nearest' })
    }
  }, [activeOption, listId])

  return (
    <Popover open={open && filtered.length > 0} onOpenChange={setOpen}>
      <PopoverPrimitive.Anchor asChild>
        <div className="relative flex w-full items-center">
          <Input
            ref={inputRef}
            id={id}
            autoFocus={autoFocus}
            placeholder={placeholder}
            role="combobox"
            aria-label={ariaLabel}
            aria-expanded={open && filtered.length > 0}
            aria-controls={listId}
            aria-autocomplete="list"
            aria-activedescendant={open && activeOption >= 0 ? `${listId}-${activeOption}` : undefined}
            className={value ? 'h-[34px] pr-7' : 'h-[34px]'}
            value={value}
            onFocus={() => { if (openOnFocus) setOpen(true) }}
            onPointerDown={() => setOpen(true)}
            onKeyDown={(event) => {
              if (event.key === 'Escape' && open) {
                event.preventDefault()
                event.stopPropagation()
                setOpen(false)
              }
              if ((event.key === 'ArrowDown' || event.key === 'ArrowUp') && filtered.length) {
                event.preventDefault()
                setOpen(true)
                setActiveOption((index) =>
                  event.key === 'ArrowDown'
                    ? Math.min(index + 1, filtered.length - 1)
                    : Math.max(index - 1, 0),
                )
              }
              if (event.key === 'Enter' && open && filtered[activeOption]) {
                event.preventDefault()
                onChange(filtered[activeOption].value)
                setOpen(false)
              }
            }}
            onChange={(event) => {
              onChange(event.target.value)
              setOpen(true)
            }}
          />
          {value ? (
            <button
              type="button"
              aria-label="清空"
              className="ui-input-clear absolute right-2"
              onClick={() => onChange('')}
            >
              <X size={14} />
            </button>
          ) : null}
        </div>
      </PopoverPrimitive.Anchor>
      <PopoverContent
        className="ui-autocomplete-dropdown p-1"
        id={listId}
        align="start"
        onOpenAutoFocus={(event) => event.preventDefault()}
        onCloseAutoFocus={(event) => event.preventDefault()}
        style={{ width: 'var(--radix-popover-trigger-width)', minWidth: 200 }}
      >
        <div role="listbox" aria-label={ariaLabel || '分组建议'}>
          {filtered.map((option, index) => (
            <button
              type="button"
              id={`${listId}-${index}`}
              role="option"
              data-active={index === activeOption || undefined}
              onMouseDown={(event) => event.preventDefault()}
              aria-selected={value === option.value}
              className="ui-autocomplete-option"
              key={option.value}
              onClick={() => {
                onChange(option.value)
                setOpen(false)
                inputRef.current?.focus()
              }}
            >
              {option.label || option.value}
            </button>
          ))}
        </div>
      </PopoverContent>
    </Popover>
  )
}

function FormField({
  label,
  htmlFor,
  error,
  className,
  style,
  children,
}: {
  label: ReactNode
  htmlFor?: string
  error?: string
  className?: string
  style?: React.CSSProperties
  children: ReactNode
}) {
  return (
    <div className={cn('grid gap-1.5', className)} style={style}>
      <Label htmlFor={htmlFor} className="text-xs text-[var(--console-muted)]">{label}</Label>
      {children}
      {error ? <p className="text-xs text-[var(--console-error)]">{error}</p> : null}
    </div>
  )
}

type NodeFormValues = Record<string, unknown>

const SUBSCRIPTION_INTERVAL_OPTIONS = [
  { value: 'disabled', label: '禁用' },
  { value: '60', label: '1 小时' },
  { value: '360', label: '6 小时' },
  { value: '720', label: '12 小时' },
  { value: '1440', label: '1 天' },
  { value: '10080', label: '7 天' },
]

interface SubscriptionFormState {
  name: string
  url: string
  group: string
  update_interval: string
  name_rewrite_rules: NameRewriteRule[]
}

const DEFAULT_SUBSCRIPTION_FORM: SubscriptionFormState = {
  name: '',
  url: '',
  group: '',
  update_interval: '60',
  name_rewrite_rules: [],
}

const DEFAULT_NODE_FORM: NodeFormValues = {
  protocol: 'snell',
  name: '',
  link: '',
  tls_mode: 'tls',
  transport: 'tcp',
  snell_version: 5,
  snell_obfs_mode: 'none',
  snell_mode: '',
  method: '2022-blake3-aes-128-gcm',
  group: '',
}

export function CustomNodesPanel({ title = '节点', nodes, loading, error, onNodesChange }: {
  title?: string
  nodes: CustomNode[]
  loading: boolean
  error?: string | null
  onNodesChange: () => void
}) {
  const isMd = useIsMd()
  const [nodeOpen, setNodeOpen] = useState(false)
  const [nodeSaving, setNodeSaving] = useState(false)
  const [editingNode, setEditingNode] = useState<CustomNode | null>(null)
  const [nodeMode, setNodeMode] = useState<'manual' | 'uri'>('manual')
  const [nodeValues, setNodeValues] = useState<NodeFormValues>(DEFAULT_NODE_FORM)
  const [nodeErrors, setNodeErrors] = useState<Record<string, string>>({})
  const [selectedGroup, setSelectedGroup] = useState<string>()
  const [groupFilterOpen, setGroupFilterOpen] = useState(false)
  const [subsListOpen, setSubsListOpen] = useState(false)
  const [detailNode, setDetailNode] = useState<CustomNode | null>(null)
  const [revealDetailSecrets, setRevealDetailSecrets] = useState(false)
  const openDetailNode = (node: CustomNode) => {
    setRevealDetailSecrets(false)
    setDetailNode(node)
  }
  const closeDetailNode = () => {
    setDetailNode(null)
    setRevealDetailSecrets(false)
  }
  const [groupMoving, setGroupMoving] = useState(false)
  const [subscriptions, setSubscriptions] = useState<CustomNodeSubscription[]>([])
  const [subscriptionsLoading, setSubscriptionsLoading] = useState(false)
  const [subscriptionsError, setSubscriptionsError] = useState<string | null>(null)
  const [subscriptionOpen, setSubscriptionOpen] = useState(false)
  const [editingSubscription, setEditingSubscription] = useState<CustomNodeSubscription | null>(null)
  const [subValues, setSubValues] = useState<SubscriptionFormState>(DEFAULT_SUBSCRIPTION_FORM)
  const [subErrors, setSubErrors] = useState<Record<string, string>>({})
  const [subscriptionSaving, setSubscriptionSaving] = useState(false)
  const [deletingSub, setDeletingSub] = useState<CustomNodeSubscription | null>(null)
  const [deletingNode, setDeletingNode] = useState<CustomNode | null>(null)
  const [deletingBusy, setDeletingBusy] = useState(false)
  const nodeSubmitLock = useRef(false)
  const subscriptionSubmitLock = useRef(false)
  const subscriptionLoadRef = useRef<{ generation: number; controller: AbortController | null }>({ generation: 0, controller: null })
  const [syncingSubscriptionID, setSyncingSubscriptionID] = useState<number | null>(null)
  // Inline group quick-edit on the group column (Popover).
  const [quickGroup, setQuickGroup] = useState<CustomNode | null>(null)
  const [quickGroupValue, setQuickGroupValue] = useState('')

  const nodeProtocol = String(nodeValues.protocol ?? '')
  const nodeTransport = String(nodeValues.transport ?? 'tcp')
  const nodeObfsType = String(nodeValues.obfs ?? '')
  const nodeSnellObfsMode = String(nodeValues.snell_obfs_mode ?? 'none')
  const nodeTLSMode = String(nodeValues.tls_mode ?? 'tls')
  const nodeSnellVersion = Number(nodeValues.snell_version ?? 5)
  const normalizedNodeLink = typeof nodeValues.link === 'string' ? nodeValues.link.trim() : ''

  const setNodeField = (key: string, value: unknown) => {
    setNodeValues((prev) => ({ ...prev, [key]: value }))
    setNodeErrors((prev) => {
      if (!(key in prev)) return prev
      const next = { ...prev }
      delete next[key]
      return next
    })
  }

  const clearSubError = (key: string) => {
    setSubErrors((prev) => {
      if (!(key in prev)) return prev
      const next = { ...prev }
      delete next[key]
      return next
    })
  }

  const loadSubscriptions = useCallback(() => {
    subscriptionLoadRef.current.controller?.abort()
    const controller = new AbortController()
    const generation = ++subscriptionLoadRef.current.generation
    subscriptionLoadRef.current.controller = controller
    setSubscriptionsLoading(true)
    setSubscriptionsError(null)
    listCustomNodeSubscriptions(controller.signal)
      .then((items) => {
        if (generation === subscriptionLoadRef.current.generation) setSubscriptions(items)
      })
      .catch((e) => {
        if (generation === subscriptionLoadRef.current.generation && !controller.signal.aborted) setSubscriptionsError(errMsg(e))
      })
      .finally(() => {
        if (generation === subscriptionLoadRef.current.generation) {
          subscriptionLoadRef.current.controller = null
          setSubscriptionsLoading(false)
        }
      })
  }, [])

  useEffect(() => {
    loadSubscriptions()
    return () => {
      subscriptionLoadRef.current.generation += 1
      subscriptionLoadRef.current.controller?.abort()
    }
  }, [loadSubscriptions])

  // Distinct groups already in use, offered as selectable options in the node
  // form. Each option shows how many nodes it currently holds; the field also
  // accepts typing a brand-new group name.
  const groupCounts = useMemo(() => {
    const counts = new Map<string, number>()
    for (const n of nodes) {
      const g = (n.group || '').trim()
      if (g) counts.set(g, (counts.get(g) ?? 0) + 1)
    }
    return counts
  }, [nodes])

  const groupOptions = useMemo(
    () => Array.from(groupCounts.keys())
      .sort((a, b) => a.localeCompare(b, 'zh'))
      .map((g) => ({ value: g, label: `${g} · ${groupCounts.get(g)}` })),
    [groupCounts],
  )

  const openNodeCreate = () => {
    setEditingNode(null)
    setNodeMode('manual')
    setNodeValues({ ...DEFAULT_NODE_FORM })
    setNodeErrors({})
    setNodeOpen(true)
  }

  const openSubscriptionCreate = () => {
    setEditingSubscription(null)
    setSubValues({ ...DEFAULT_SUBSCRIPTION_FORM, name_rewrite_rules: [] })
    setSubErrors({})
    setSubscriptionOpen(true)
  }

  const openSubscriptionEdit = (subscription: CustomNodeSubscription) => {
    setEditingSubscription(subscription)
    setSubValues({
      name: subscription.name,
      url: subscription.url,
      group: subscription.group || '',
      update_interval: subscription.auto_update === false
        ? 'disabled'
        : String(subscription.update_interval_minutes || 60),
      name_rewrite_rules: (subscription.name_rewrite_rules || []).map((rule) => {
        const action = rule.action === 'replace_text' ? 'rename' : (rule.action || 'rename')
        return {
          action,
          pattern: action === 'rename' && rule.match_mode === 'regexp' && !rule.pattern.startsWith('re:') ? `re:${rule.pattern}` : rule.pattern,
          replacement: rule.replacement || '',
          match_mode: rule.match_mode,
        }
      }),
    })
    setSubErrors({})
    setSubscriptionOpen(true)
  }

  const saveSubscription = async (e?: React.FormEvent) => {
    e?.preventDefault()
    if (subscriptionSubmitLock.current) return

    const errors: Record<string, string> = {}
    if (!subValues.name.trim()) errors.name = '请输入订阅名称'
    if (!subValues.url.trim()) errors.url = '请输入 HTTP(S) 订阅链接'
    else if (!/^https?:\/\/\S+$/i.test(subValues.url.trim())) errors.url = '订阅链接必须以 http:// 或 https:// 开头'

    subValues.name_rewrite_rules.forEach((rule, index) => {
      if (!String(rule.pattern ?? '').trim()) {
        errors[`rule_${index}_pattern`] = rule.action === 'exclude_protocol' ? '请输入协议' : '请输入匹配内容'
      }
    })

    if (Object.keys(errors).length > 0) {
      setSubErrors(errors)
      return
    }

    subscriptionSubmitLock.current = true
    setSubscriptionSaving(true)
    try {
      const autoUpdate = subValues.update_interval !== 'disabled'
      const body = {
        name: subValues.name.trim(),
        url: subValues.url.trim(),
        group: subValues.group.trim(),
        auto_update: autoUpdate,
        update_interval_minutes: autoUpdate
          ? (Number(subValues.update_interval) || 60)
          : (editingSubscription?.update_interval_minutes ?? 60),
        base_sort_order: editingSubscription?.base_sort_order ?? 0,
        name_rewrite_rules: subValues.name_rewrite_rules.map((rule) => {
          const action = rule.action === 'replace_text' ? 'rename' : (rule.action || 'rename')
          const pattern = String(rule.pattern ?? '')
          return {
            action,
            pattern,
            replacement: action === 'rename' ? String(rule.replacement ?? '') : '',
            match_mode: action === 'rename' ? (pattern.startsWith('re:') ? ('regexp' as const) : ('text' as const)) : undefined,
          }
        }),
      }
      if (editingSubscription) {
        await updateCustomNodeSubscription(editingSubscription.id, body)
        message.success('订阅已保存')
      } else {
        const result = await createCustomNodeSubscription(body)
        if (result.sync_error) {
          message.warning(`订阅已保存，首次同步失败：${result.sync_error}`)
        } else if (result.sync.skipped) {
          message.warning(`订阅已保存，部分同步失败：${result.subscription.last_error}`)
        } else {
          message.success(`订阅已保存并同步 ${result.sync.total} 个节点${result.sync.filtered ? `，过滤 ${result.sync.filtered} 个` : ''}`)
        }
      }
      setSubscriptionOpen(false)
      loadSubscriptions()
      onNodesChange()
    } catch (err) {
      message.error(errMsg(err))
    } finally {
      subscriptionSubmitLock.current = false
      setSubscriptionSaving(false)
    }
  }

  const syncSubscription = async (subscription: CustomNodeSubscription) => {
    setSyncingSubscriptionID(subscription.id)
    try {
      const result = await syncCustomNodeSubscription(subscription.id)
      const summary = `当前 ${result.sync.total} 个节点，新增 ${result.sync.created}，更新 ${result.sync.updated}，删除 ${result.sync.deleted}${result.sync.filtered ? `，过滤 ${result.sync.filtered}` : ''}`
      if (result.sync.skipped) message.warning(`部分同步完成：${summary}；${result.subscription.last_error}`)
      else message.success(`同步完成：${summary}`)
      loadSubscriptions()
      onNodesChange()
    } catch (e) {
      message.error(errMsg(e))
      loadSubscriptions()
    } finally {
      setSyncingSubscriptionID(null)
    }
  }

  const confirmDeleteSubscription = async () => {
    if (!deletingSub) return
    setDeletingBusy(true)
    try {
      await deleteCustomNodeSubscription(deletingSub.id)
      message.success('订阅及其节点已删除')
      setDeletingSub(null)
      loadSubscriptions()
      onNodesChange()
    } catch (e) {
      message.error(errMsg(e))
    } finally {
      setDeletingBusy(false)
    }
  }

  const openNodeEdit = (n: CustomNode) => {
    if (n.subscription_id) return
    setEditingNode(n)
    setNodeMode(n.link?.trim() ? 'uri' : 'manual')
    const p = n.params ?? {}
    setNodeValues({
      name: n.name,
      group: n.group || '',
      link: n.link,
      protocol: n.protocol,
      address: n.address,
      port: n.port,
      uuid: p.uuid,
      password: p.password,
      method: p.method,
      flow: p.flow,
      tls_mode: p.tls ?? (n.protocol === 'http' ? 'none' : 'tls'),
      sni: p.sni,
      pbk: p.pbk,
      sid: p.sid,
      fingerprint: p.fingerprint,
      alpn: p.alpn,
      insecure: !!p.insecure,
      transport: p.transport ?? 'tcp',
      path: p.path,
      host: p.host,
      congestion_control: p.congestion_control,
      // Match the backend's normalization of historical TUIC relay modes.
      udp_relay_mode: p.udp_relay_mode && p.udp_relay_mode !== 'quic' ? 'native' : p.udp_relay_mode,
      udp_over_stream: !!p.udp_over_stream,
      ss_plugin: p.ss_plugin,
      obfs: p.obfs,
      obfs_password: p.obfs_password,
      gecko_min_packet_size: p.gecko_min_packet_size,
      gecko_max_packet_size: p.gecko_max_packet_size,
      up_mbps: p.up_mbps,
      down_mbps: p.down_mbps,
      psk: p.psk,
      snell_version: p.version ?? 5,
      snell_obfs_mode: p.obfs_mode ?? 'none',
      snell_obfs_host: p.obfs_host,
      snell_mode: p.mode === 'default' ? '' : (p.mode ?? ''),
      username: p.username,
      all_users: n.all_users,
    })
    setNodeErrors({})
    setNodeOpen(true)
  }

  const submitNode = async (e?: React.FormEvent) => {
    e?.preventDefault()
    if (nodeSubmitLock.current) return

    const errors: Record<string, string> = {}
    if (nodeMode === 'uri') {
      if (!normalizedNodeLink) errors.link = '请粘贴节点 URI 链接'
    } else {
      if (!nodeProtocol) errors.protocol = '请选择协议'
      if (!String(nodeValues.address ?? '').trim()) errors.address = '请填写地址'
      const port = nodeValues.port
      if (port === undefined || port === null || port === '' || Number.isNaN(Number(port))) {
        errors.port = '请填写端口'
      }
      if (HAS_UUID.includes(nodeProtocol) && !String(nodeValues.uuid ?? '').trim()) {
        errors.uuid = '请填写 UUID'
      }
      if (HAS_PASSWORD.includes(nodeProtocol) && !String(nodeValues.password ?? '').trim()) {
        errors.password = '请填写密码'
      }
      if (nodeProtocol === 'snell') {
        const psk = String(nodeValues.psk ?? '')
        if (!psk) {
          errors.psk = '请填写 PSK'
        } else if (nodeSnellVersion === 6) {
          const bytes = new TextEncoder().encode(psk).length
          if (bytes < 12 || bytes > 255) {
            errors.psk = 'Snell v6 的 PSK 长度必须在 12-255 字节之间'
          }
        }
      }
      if (HAS_TLS.includes(nodeProtocol) && nodeTLSMode === 'reality' && !String(nodeValues.pbk ?? '').trim()) {
        errors.pbk = '请填写公钥'
      }
    }

    if (Object.keys(errors).length > 0) {
      setNodeErrors(errors)
      return
    }

    nodeSubmitLock.current = true
    setNodeSaving(true)
    try {
      const typedName = typeof nodeValues.name === 'string' ? nodeValues.name.trim() : ''
      const body: Record<string, unknown> = {
        name: nodeMode === 'manual' ? (typedName || editingNode?.name || '') : editingNode?.name,
        group: typeof nodeValues.group === 'string' ? nodeValues.group.trim() : '',
        // 归属在「节点分配」里统一管理：新增默认不分配给任何用户，
        // 管理员在节点分配弹窗里勾选后才对指定用户可见；编辑保持原受众。
        all_users: editingNode ? editingNode.all_users : false,
        user_ids: editingNode && !editingNode.all_users ? editingNode.user_ids ?? [] : [],
        excluded_user_ids: editingNode && editingNode.all_users ? editingNode.excluded_user_ids ?? [] : [],
        sort_order: editingNode?.sort_order ?? 0,
      }
      if (nodeMode === 'uri') {
        const sameLink = editingNode?.link === normalizedNodeLink
        Object.assign(body, {
          link: normalizedNodeLink,
          protocol: sameLink ? editingNode.protocol : '',
          address: sameLink ? editingNode.address : '',
          port: sameLink ? editingNode.port : undefined,
          params: sameLink ? editingNode.params : null,
        })
      } else {
        Object.assign(body, {
          link: '',
          protocol: nodeValues.protocol,
          address: typeof nodeValues.address === 'string' ? nodeValues.address.trim() : '',
          port: typeof nodeValues.port === 'number' ? nodeValues.port : Number(nodeValues.port),
          params: buildCustomNodeParams(editingNode, nodeValues),
        })
      }
      if (editingNode) await updateCustomNode(editingNode.id, body)
      else await createCustomNode(body)
      message.success('已保存')
      setNodeOpen(false)
      onNodesChange()
    } catch (err) {
      message.error(errMsg(err))
    } finally {
      nodeSubmitLock.current = false
      setNodeSaving(false)
    }
  }

  const confirmDeleteNode = async () => {
    if (!deletingNode) return
    setDeletingBusy(true)
    try {
      await deleteCustomNode(deletingNode.id)
      setDeletingNode(null)
      onNodesChange()
    } catch (e) {
      message.error(errMsg(e))
    } finally {
      setDeletingBusy(false)
    }
  }

  // Move a manually managed node into a group. An empty group moves it back
  // to 未分组.
  const moveToGroup = async (ids: number[], group: string) => {
    if (ids.length === 0) return false
    const clean = group.trim()
    try {
      await batchSetCustomNodeGroup(ids, clean)
      message.success(clean ? `已移动到「${clean}」` : '已移出分组（未分组）')
      onNodesChange()
      return true
    } catch (e) {
      message.error(errMsg(e))
      return false
    }
  }

  // ---- inline group quick-edit (click the group tag on a row) ----

  const openQuickGroup = (n: CustomNode) => {
    setQuickGroup(n)
    setQuickGroupValue((n.group || '').trim())
  }

  const closeQuickGroup = () => {
    if (groupMoving) return
    setQuickGroup(null)
  }

  const saveQuickGroup = async () => {
    if (!quickGroup) return
    setGroupMoving(true)
    try {
      if (await moveToGroup([quickGroup.id], quickGroupValue)) setQuickGroup(null)
    } finally {
      setGroupMoving(false)
    }
  }

  // Integrated group filter options shown inside the card's 分组 header popover.
  const groupFilterOptions = useMemo(() => {
    const opts: { label: string; value: string }[] = [
      { label: '全部分组', value: ALL_GROUPS_SENTINEL },
      ...groupOptions.map((g) => ({ label: g.value, value: g.value })),
    ]
    if (nodes.some((n) => !(n.group || '').trim())) {
      opts.push({ label: '未分组', value: '__none__' })
    }
    return opts
  }, [groupOptions, nodes])

  const filteredNodes = useMemo(() => {
    if (!selectedGroup) return nodes
    return nodes.filter((node) => {
      const group = (node.group || '').trim()
      return group ? group === selectedGroup : selectedGroup === '__none__'
    })
  }, [nodes, selectedGroup])

  const detailParams = useMemo(() => {
    if (!detailNode) return []
    const source = detailNode.detail?.params ?? detailNode.params ?? {}
    return Object.entries(source)
      .filter(([key, value]) => !['服务器', '端口', '协议'].includes(key) && hasPreviewValue(value))
      .map(([key, value]) => [detailParamLabels[key] ?? key, detailValue(value)] as const)
  }, [detailNode])

  const hasDetailSecrets = Boolean(detailNode?.detail?.uri)
    || detailParams.some(([label, value]) => !!value && isSensitiveDetailKey(label))

  const detailSubscription = detailNode?.subscription_id
    ? subscriptions.find((subscription) => subscription.id === detailNode.subscription_id)
    : undefined

  const nodeAddress = (node: CustomNode) => {
    const address = node.detail?.address || node.address
    const port = node.detail?.port || node.port
    return formatHostPort(address, port)
  }

  const syncLabel = (subscription: CustomNodeSubscription) => subscription.last_sync_at
    ? formatMonthDayHM(subscription.last_sync_at)
    : '尚未同步'

  const subscriptionActions = (subscription: CustomNodeSubscription) => (
    <span className="ui-row-actions">
      <Button
        size="icon-sm"
        variant="ghost"
        className="size-7 text-[var(--console-muted)] hover:text-[var(--console-ink)]"
        title="立即同步"
        aria-label={`同步 ${subscription.name}`}
        disabled={syncingSubscriptionID === subscription.id}
        onClick={() => void syncSubscription(subscription)}
      >
        <RotateCw className={cn('size-3.5', syncingSubscriptionID === subscription.id && 'animate-spin')} />
      </Button>
      <Button
        size="icon-sm"
        variant="ghost"
        className="size-7 text-[var(--console-muted)] hover:text-[var(--console-ink)]"
        title="编辑"
        aria-label={`编辑 ${subscription.name}`}
        onClick={() => openSubscriptionEdit(subscription)}
      >
        <Pencil className="size-3.5" />
      </Button>
      <Button
        size="icon-sm"
        variant="ghost"
        className="size-7 text-[var(--console-muted)] hover:text-[var(--console-error)]"
        title="删除"
        aria-label={`删除 ${subscription.name}`}
        onClick={() => setDeletingSub(subscription)}
      >
        <Trash2 className="size-3.5" />
      </Button>
    </span>
  )

  const subscriptionStatus = (subscription: CustomNodeSubscription) => {
    if (subscription.last_sync_status === 'partial') {
      return <StatusDetail tone="warn" label="部分成功" detail={subscription.last_error} />
    }
    if (subscription.last_sync_status === 'failed' || (!subscription.last_sync_status && subscription.last_error)) {
      return <StatusDetail tone="error" label="同步失败" detail={subscription.last_error} />
    }
    return subscription.last_success_at || subscription.last_sync_at
      ? <Status tone="ok">正常</Status>
      : <Status tone="off">待同步</Status>
  }

  const activeGroupLabel = selectedGroup === '__none__' ? '未分组' : selectedGroup
  const groupHeaderFilter = (
    <Popover open={groupFilterOpen} onOpenChange={setGroupFilterOpen}>
      <PopoverTrigger asChild>
        <button
          type="button"
          aria-label="按分组筛选"
          className={cn(
            'inline-flex max-w-full items-center gap-1 rounded px-1.5 py-0.5 -ml-1.5 text-xs font-medium transition-colors cursor-pointer hover:bg-[var(--console-border)]/45 hover:text-[var(--console-ink)]',
            activeGroupLabel ? 'text-[var(--console-ink)]' : 'text-[var(--console-muted)]',
          )}
        >
          <span className="truncate">{activeGroupLabel ? `分组 · ${activeGroupLabel}` : '分组'}</span>
          <ChevronDown className="size-3 shrink-0 opacity-70" />
        </button>
      </PopoverTrigger>
      <PopoverContent align="start" className="w-40 p-1">
        <div className="flex max-h-64 flex-col gap-0.5 overflow-y-auto" role="listbox" aria-label="分组筛选">
          {groupFilterOptions.map((opt) => {
            const isSelected = opt.value === ALL_GROUPS_SENTINEL ? !selectedGroup : selectedGroup === opt.value
            return (
              <button
                key={opt.value}
                type="button"
                role="option"
                aria-selected={isSelected}
                className={cn(
                  'flex w-full items-center gap-1.5 rounded-md px-2.5 py-1.5 text-left text-[13px] transition-colors cursor-pointer hover:bg-[var(--console-surface)]',
                  isSelected ? 'bg-[var(--console-surface)] font-medium text-[var(--console-ink)]' : 'text-[var(--console-muted)]',
                )}
                onClick={() => {
                  setSelectedGroup(opt.value === ALL_GROUPS_SENTINEL ? undefined : opt.value)
                  setGroupFilterOpen(false)
                }}
              >
                <Check className={cn('size-3.5 shrink-0', isSelected ? 'opacity-100' : 'opacity-0')} />
                <span className="truncate">{opt.label}</span>
              </button>
            )
          })}
        </div>
      </PopoverContent>
    </Popover>
  )

  const handleProtocolChange = (protocol: string) => {
    setNodeValues((prev) => {
      const next: NodeFormValues = { ...prev, protocol }
      const curTls = prev.tls_mode
      if (protocol === 'http') {
        next.tls_mode = 'none'
      } else if (protocol === 'trojan') {
        if (curTls !== 'tls' && curTls !== 'reality') next.tls_mode = 'tls'
      } else if (TLS_REALITY.includes(protocol)) {
        if (prev.protocol === 'http' && !['vless', 'vmess'].includes(protocol)) next.tls_mode = 'tls'
      } else if (HAS_TLS.includes(protocol)) {
        next.tls_mode = 'tls'
      }
      return next
    })
    setNodeErrors((prev) => {
      if (!('protocol' in prev)) return prev
      const next = { ...prev }
      delete next.protocol
      return next
    })
  }

  const updateRule = (index: number, patch: Partial<NameRewriteRule>) => {
    setSubValues((prev) => ({
      ...prev,
      name_rewrite_rules: prev.name_rewrite_rules.map((r, i) => (i === index ? { ...r, ...patch } : r)),
    }))
    clearSubError(`rule_${index}_pattern`)
  }

  const moveRule = (from: number, to: number) => {
    setSubValues((prev) => {
      const next = [...prev.name_rewrite_rules]
      const [item] = next.splice(from, 1)
      next.splice(to, 0, item)
      return { ...prev, name_rewrite_rules: next }
    })
  }

  const removeRule = (index: number) => {
    setSubValues((prev) => ({
      ...prev,
      name_rewrite_rules: prev.name_rewrite_rules.filter((_, i) => i !== index),
    }))
  }

  const deletingNodeLabel = deletingNode
    ? (deletingNode.name || deletingNode.link.slice(0, 24) || formatHostPort(deletingNode.address, deletingNode.port, '未命名'))
    : ''

  return (
    <>
      <PageHeader
        title={title}
        actions={
          <>
            <Button
              variant="outline"
              className="h-[34px] gap-1.5 px-3 text-[13px]"
              onClick={() => setSubsListOpen(true)}
            >
              <Link2 className="size-3.5" />
              订阅源
            </Button>
            <Button className="h-[34px] gap-1.5 px-3 text-[13px]" onClick={openNodeCreate}>
              <Plus className="size-3.5" />
              新增节点
            </Button>
          </>
        }
      />

      <RequestState loading={loading} error={error} hasData={nodes.length > 0} empty={!loading && !error && nodes.length === 0} emptyDescription="暂无节点" onRetry={onNodesChange}>
          {isMd ? (
            <div className="overflow-hidden rounded-[var(--app-radius)] border border-[var(--console-border)] bg-[var(--console-container)]">
              <Table
                className="um-table min-w-[820px] table-fixed"
                containerClassName={filteredNodes.length > 10 ? 'overflow-auto' : undefined}
                containerStyle={filteredNodes.length > 10 ? { maxHeight: 'min(560px, calc(100vh - 200px))' } : undefined}
              >
                <TableHeader className="sticky top-0 z-10 bg-[var(--console-surface)] shadow-[inset_0_-1px_0_var(--console-border)]">
                  <TableRow className="border-b-0 bg-[var(--console-surface)] hover:bg-[var(--console-surface)]">
                    <TableHead className="h-10 w-[28%] bg-[var(--console-surface)] px-4 text-xs font-medium text-[var(--console-muted)]">名称</TableHead>
                    <TableHead className="h-10 w-[16%] bg-[var(--console-surface)] px-4 text-xs font-medium text-[var(--console-muted)]">{groupHeaderFilter}</TableHead>
                    <TableHead className="h-10 w-[14%] bg-[var(--console-surface)] px-4 text-xs font-medium text-[var(--console-muted)]">类型</TableHead>
                    <TableHead className="h-10 w-[30%] bg-[var(--console-surface)] px-4 text-xs font-medium text-[var(--console-muted)]">地址</TableHead>
                    <TableHead className="h-10 w-[12%] bg-[var(--console-surface)] px-4 text-right text-xs font-medium text-[var(--console-muted)]">
                      <span className="sr-only">操作</span>
                    </TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {filteredNodes.length === 0 ? (
                    <TableRow className="hover:bg-transparent">
                      <TableCell colSpan={5} className="h-24 text-center text-[13px] text-[var(--console-faint)]">
                        {selectedGroup ? '没有匹配的节点' : '暂无节点'}
                      </TableCell>
                    </TableRow>
                  ) : (
                    filteredNodes.map((n) => {
                      const protoKey = n.link && n.link.trim() ? protocolOf(n.link) : n.protocol
                      const address = nodeAddress(n)
                      return (
                        <TableRow
                          key={n.id}
                          className="um-clickable-row border-b border-[var(--console-border)] last:border-0 hover:bg-[var(--console-surface)]/70"
                          onClick={(event) => {
                            const target = event.target as HTMLElement
                            if (target.closest('.custom-node-row-action, button, input')) return
                            openDetailNode(n)
                          }}
                        >
                          <TableCell className="truncate px-4 py-3">
                            <span className="um-node-title">{nodeDisplayName(n)}</span>
                          </TableCell>
                          <TableCell className="px-4 py-3">
                            {n.subscription_id ? (
                              <span className="um-group-label" title="由订阅管理">{n.group?.trim() || '未分组'}</span>
                            ) : (
                              <span className="custom-node-row-action">
                                <Popover
                                  open={quickGroup?.id === n.id}
                                  onOpenChange={(open) => {
                                    if (open) {
                                      openQuickGroup(n)
                                    } else if (!groupMoving) {
                                      setQuickGroup((current) => (current?.id === n.id ? null : current))
                                    }
                                  }}
                                >
                                  <PopoverTrigger asChild>
                                    <button
                                      type="button"
                                      className={`um-group-button${n.group && n.group.trim() ? '' : ' is-empty'}`}
                                      aria-label={`修改分组：${n.group?.trim() || '未分组'}`}
                                    >
                                      <span>{n.group && n.group.trim() ? n.group.trim() : '未分组'}</span>
                                      <ChevronDown />
                                    </button>
                                  </PopoverTrigger>
                                  <PopoverContent className="w-64 p-3" align="start">
                                    <div className="flex flex-col gap-2.5">
                                      <div className="relative flex w-full items-center">
                                        <Input
                                          autoFocus
                                          className={quickGroupValue ? 'h-[34px] pr-7' : 'h-[34px]'}
                                          value={quickGroupValue}
                                          placeholder="分组名"
                                          onChange={(e) => setQuickGroupValue(e.target.value)}
                                          onKeyDown={(e) => {
                                            if (e.key === 'Enter') {
                                              e.preventDefault()
                                              void saveQuickGroup()
                                            }
                                          }}
                                        />
                                        {quickGroupValue ? (
                                          <button
                                            type="button"
                                            aria-label="清空"
                                            className="ui-input-clear absolute right-2"
                                            onClick={() => setQuickGroupValue('')}
                                          >
                                            <X size={14} />
                                          </button>
                                        ) : null}
                                      </div>
                                      {groupOptions.length > 0 && (
                                        <div className="flex max-h-32 flex-col gap-0.5 overflow-y-auto">
                                          {groupOptions
                                            .filter((opt) => !quickGroupValue.trim() || opt.value.toLowerCase().includes(quickGroupValue.trim().toLowerCase()))
                                            .slice(0, 12)
                                            .map((opt) => (
                                              <button
                                                key={opt.value}
                                                type="button"
                                                className="ui-autocomplete-option"
                                                onClick={() => setQuickGroupValue(opt.value)}
                                              >
                                                {opt.label}
                                              </button>
                                            ))}
                                        </div>
                                      )}
                                      <div className="flex justify-end gap-2">
                                        <Button size="sm" variant="outline" className="h-7 px-2.5 text-xs" onClick={closeQuickGroup}>取消</Button>
                                        <Button size="sm" className="h-7 px-2.5 text-xs" loading={groupMoving} onClick={() => void saveQuickGroup()}>保存</Button>
                                      </div>
                                    </div>
                                  </PopoverContent>
                                </Popover>
                              </span>
                            )}
                          </TableCell>
                          <TableCell className="px-4 py-3">
                            <span className="ui-tag">{nodeTypeLabel[protoKey] || protoKey || '-'}</span>
                          </TableCell>
                          <TableCell className="truncate px-4 py-3">
                            {address ? <span className="mono muted" title={address}>{address}</span> : <span className="faint">—</span>}
                          </TableCell>
                          <TableCell className="px-4 py-3 text-right">
                            <span className="ui-row-actions custom-node-row-action">
                              <Button
                                size="icon-sm"
                                variant="ghost"
                                className="size-7 text-[var(--console-muted)] hover:text-[var(--console-ink)]"
                                title="详情"
                                aria-label={`查看 ${n.name || '节点'}`}
                                onClick={() => openDetailNode(n)}
                              >
                                <Eye className="size-3.5" />
                              </Button>
                              <Button
                                size="icon-sm"
                                variant="ghost"
                                className="size-7 text-[var(--console-muted)] hover:text-[var(--console-ink)]"
                                disabled={!!n.subscription_id}
                                title={n.subscription_id ? '由外部订阅托管，无法直接编辑' : '编辑'}
                                aria-label={`编辑 ${n.name || '节点'}`}
                                onClick={() => openNodeEdit(n)}
                              >
                                <Pencil className="size-3.5" />
                              </Button>
                              <Button
                                size="icon-sm"
                                variant="ghost"
                                className="size-7 text-[var(--console-muted)] hover:text-[var(--console-error)]"
                                title="删除"
                                aria-label={`删除 ${n.name || '节点'}`}
                                onClick={() => setDeletingNode(n)}
                              >
                                <Trash2 className="size-3.5" />
                              </Button>
                            </span>
                          </TableCell>
                        </TableRow>
                      )
                    })
                  )}
                </TableBody>
              </Table>
            </div>
          ) : (
            <div className="ui-card um-node-m-list">
              <div className="flex items-center border-b border-[var(--console-border)] bg-[var(--console-surface)] px-3.5 py-2">
                {groupHeaderFilter}
              </div>
              <div className="um-node-m-scroll">
                {filteredNodes.length === 0 ? (
                  <div className="ui-empty">{selectedGroup ? '没有匹配的节点' : '暂无节点'}</div>
                ) : filteredNodes.map((n) => {
                  const key = n.link && n.link.trim() ? protocolOf(n.link) : n.protocol
                  const address = nodeAddress(n)
                  return (
                    <div key={n.id} className="um-node-m-row" onClick={(event) => {
                      const target = event.target as HTMLElement
                      if (target.closest('.custom-node-row-action, button, input')) return
                      openDetailNode(n)
                    }}>
                      <div className="um-node-m-head">
                        <span className="um-strong um-node-m-name">{n.name || '未命名节点'}</span>
                        <span className="ui-tag">{nodeTypeLabel[key] || key || '-'}</span>
                        <span className="ui-row-actions custom-node-row-action um-node-m-actions">
                          <Button size="icon-sm" variant="ghost" className="size-7 text-[var(--console-muted)] hover:text-[var(--console-ink)]" title="详情" aria-label={`查看 ${n.name || '节点'}`} onClick={() => openDetailNode(n)}>
                            <Eye className="size-3.5" />
                          </Button>
                          <Button size="icon-sm" variant="ghost" className="size-7 text-[var(--console-muted)] hover:text-[var(--console-ink)]" disabled={!!n.subscription_id} title={n.subscription_id ? '由外部订阅托管，无法直接编辑' : '编辑'} aria-label={`编辑 ${n.name || '节点'}`} onClick={() => openNodeEdit(n)}>
                            <Pencil className="size-3.5" />
                          </Button>
                          <Button size="icon-sm" variant="ghost" className="size-7 text-[var(--console-muted)] hover:text-[var(--console-error)]" title="删除" aria-label={`删除 ${n.name || '节点'}`} onClick={() => setDeletingNode(n)}>
                            <Trash2 className="size-3.5" />
                          </Button>
                        </span>
                      </div>
                      <div className="um-node-m-meta">
                        <span>{n.group?.trim() || '未分组'}</span>
                        {address ? <span className="mono um-node-m-addr">{address}</span> : null}
                      </div>
                    </div>
                  )
                })}
              </div>
            </div>
          )}
      </RequestState>

      {/* Subscriptions Manager Dialog (aligned with DomainsPage DNS 账号 Dialog) */}
      <Dialog open={subsListOpen} onOpenChange={setSubsListOpen}>
        <DialogContent className="gap-5 rounded-[var(--app-radius)] border-[var(--console-border)] bg-[var(--console-container)] p-6 sm:max-w-[680px]">
          <DialogHeader>
            <DialogTitle className="text-[15px] font-semibold">订阅源</DialogTitle>
          </DialogHeader>
          <RequestState
            loading={subscriptionsLoading}
            error={subscriptionsError}
            hasData={subscriptions.length > 0}
            empty={false}
            onRetry={loadSubscriptions}
          >
            <div className="overflow-hidden rounded-[var(--app-radius-pop)] border border-[var(--console-border)]">
              <Table
                className="um-table min-w-[560px]"
                containerClassName={subscriptions.length > MAX_VISIBLE_SUBSCRIPTIONS ? 'overflow-auto' : undefined}
                containerStyle={subscriptions.length > MAX_VISIBLE_SUBSCRIPTIONS ? { maxHeight: SUBSCRIPTION_TABLE_SCROLL_HEIGHT } : undefined}
              >
                <TableHeader className="sticky top-0 z-10 bg-[var(--console-surface)] shadow-[inset_0_-1px_0_var(--console-border)]">
                  <TableRow className="border-b-0 bg-[var(--console-surface)] hover:bg-[var(--console-surface)]">
                    <TableHead className="h-9 bg-[var(--console-surface)] px-3 text-xs font-medium text-[var(--console-muted)]">名称</TableHead>
                    <TableHead className="h-9 w-[100px] bg-[var(--console-surface)] px-3 text-xs font-medium text-[var(--console-muted)]">分组</TableHead>
                    <TableHead className="h-9 w-[64px] bg-[var(--console-surface)] px-3 text-xs font-medium text-[var(--console-muted)]">节点</TableHead>
                    <TableHead className="h-9 w-[96px] bg-[var(--console-surface)] px-3 text-xs font-medium text-[var(--console-muted)]">状态</TableHead>
                    <TableHead className="h-9 w-[116px] bg-[var(--console-surface)] px-3 text-xs font-medium text-[var(--console-muted)]">最近同步</TableHead>
                    <TableHead className="h-9 w-[104px] bg-[var(--console-surface)] px-3 text-right text-xs font-medium text-[var(--console-muted)]">
                      <span className="sr-only">操作</span>
                    </TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {subscriptions.length === 0 ? (
                    <TableRow className="hover:bg-transparent">
                      <TableCell colSpan={6} className="h-20 text-center text-[13px] text-[var(--console-faint)]">
                        暂无订阅源
                      </TableCell>
                    </TableRow>
                  ) : (
                    subscriptions.map((subscription) => (
                      <TableRow key={subscription.id} className="border-b border-[var(--console-border)] last:border-0 hover:bg-[var(--console-surface)]/70">
                        <TableCell className="max-w-[200px] truncate px-3 py-2.5">
                          <button
                            type="button"
                            className="um-strong cursor-pointer text-left hover:underline"
                            title={subscription.url}
                            onClick={() => {
                              setSelectedGroup(subscription.group?.trim() || '__none__')
                              setSubsListOpen(false)
                            }}
                          >
                            {subscription.name}
                          </button>
                        </TableCell>
                        <TableCell className="max-w-[100px] truncate px-3 py-2.5">
                          {subscription.group?.trim() ? <span className="muted">{subscription.group}</span> : <span className="faint">—</span>}
                        </TableCell>
                        <TableCell className="px-3 py-2.5">
                          <span className="mono">{subscription.node_count}</span>
                        </TableCell>
                        <TableCell className="px-3 py-2.5">{subscriptionStatus(subscription)}</TableCell>
                        <TableCell className="px-3 py-2.5">
                          <span className="mono muted text-xs" title={subscription.last_sync_at ? formatDateTime(subscription.last_sync_at) : undefined}>
                            {syncLabel(subscription)}
                          </span>
                        </TableCell>
                        <TableCell className="px-3 py-2.5 text-right">{subscriptionActions(subscription)}</TableCell>
                      </TableRow>
                    ))
                  )}
                </TableBody>
              </Table>
            </div>
          </RequestState>
          <DialogFooter className="sm:justify-between">
            <Button className="h-[34px] gap-1.5 px-3 text-[13px]" onClick={openSubscriptionCreate}>
              <Plus className="size-3.5" />
              新增订阅
            </Button>
            <Button variant="outline" onClick={() => setSubsListOpen(false)}>
              关闭
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      {/* 订阅弹窗 */}
      <Dialog open={subscriptionOpen} onOpenChange={setSubscriptionOpen}>
        <DialogContent className="um-modal um-source-modal max-h-[88vh] gap-5 overflow-y-auto rounded-[var(--app-radius)] border-[var(--console-border)] bg-[var(--console-container)] p-6 sm:max-w-[600px]">
          <DialogHeader>
            <DialogTitle className="text-[15px] font-semibold">{editingSubscription ? '编辑订阅' : '新增订阅'}</DialogTitle>
          </DialogHeader>
          <form onSubmit={(e) => void saveSubscription(e)} className="grid gap-4">
            <FieldGroup>
              <FieldGroup>
                <FieldGroup className="um-source-grid">
                  <FormField label="名称" htmlFor="sub-name" error={subErrors.name}>
                    <Input
                      id="sub-name"
                      className="h-[34px]"
                      value={subValues.name}
                      aria-invalid={Boolean(subErrors.name)}
                      onChange={(e) => {
                        setSubValues((prev) => ({ ...prev, name: e.target.value }))
                        clearSubError('name')
                      }}
                    />
                  </FormField>
                  <FormField label="节点分组" htmlFor="sub-group">
                    <GroupAutoComplete
                      id="sub-group"
                      value={subValues.group}
                      onChange={(group) => setSubValues((prev) => ({ ...prev, group }))}
                      options={groupOptions}
                    />
                  </FormField>
                </FieldGroup>
                <div className="grid grid-cols-2 items-start gap-3 max-sm:grid-cols-1">
                  <FormField label="订阅链接" htmlFor="sub-url" error={subErrors.url}>
                    <Input
                      id="sub-url"
                      className="h-[34px]"
                      spellCheck={false}
                      value={subValues.url}
                      aria-invalid={Boolean(subErrors.url)}
                      onChange={(e) => {
                        setSubValues((prev) => ({ ...prev, url: e.target.value }))
                        clearSubError('url')
                      }}
                    />
                  </FormField>
                  <FormField label="更新间隔" htmlFor="sub-update-interval">
                    <SimpleSelect
                      id="sub-update-interval"
                      aria-label="更新间隔"
                      value={subValues.update_interval}
                      onValueChange={(update_interval) => setSubValues((prev) => ({ ...prev, update_interval }))}
                      options={
                        SUBSCRIPTION_INTERVAL_OPTIONS.some((opt) => opt.value === subValues.update_interval)
                          ? SUBSCRIPTION_INTERVAL_OPTIONS
                          : [
                              ...SUBSCRIPTION_INTERVAL_OPTIONS,
                              {
                                value: subValues.update_interval,
                                label: `${subValues.update_interval} 分钟`,
                              },
                            ]
                      }
                    />
                  </FormField>
                </div>
              </FieldGroup>

              <div className="flex flex-col gap-2.5">
                <div className="flex items-center justify-between gap-2">
                  <span className="text-[13px] font-medium text-[var(--console-muted)]">正则过滤</span>
                  <Button
                    type="button"
                    variant="ghost"
                    size="sm"
                    className="h-7 gap-1 px-2 text-xs text-[var(--console-muted)] hover:text-[var(--console-ink)]"
                    disabled={subValues.name_rewrite_rules.length >= 50}
                    onClick={() => setSubValues((prev) => ({
                      ...prev,
                      name_rewrite_rules: [
                        ...prev.name_rewrite_rules,
                        { action: 'rename', pattern: '', replacement: '', match_mode: 'text' },
                      ],
                    }))}
                  >
                    <Plus className="size-3.5" />
                    {subValues.name_rewrite_rules.length >= 50 ? '已达 50 条上限' : '添加正则'}
                  </Button>
                </div>
                {subValues.name_rewrite_rules.length > 0 && (
                  <FieldGroup className="gap-3">
                    {subValues.name_rewrite_rules.map((rule, index) => {
                      const action = rule.action || 'rename'
                      const patternError = subErrors[`rule_${index}_pattern`]
                      return (
                        <FieldSet className="um-source-rule" key={index}>
                          <div className="um-source-rule-head">
                            <span>规则 {index + 1}</span>
                            <div className="ui-row-actions">
                              <Button
                                type="button"
                                variant="ghost"
                                size="icon-sm"
                                className="size-7 text-[var(--console-muted)] hover:text-[var(--console-ink)]"
                                title="上移"
                                aria-label="上移规则"
                                disabled={index === 0}
                                onClick={() => moveRule(index, index - 1)}
                              >
                                <ChevronUp className="size-3.5" />
                              </Button>
                              <Button
                                type="button"
                                variant="ghost"
                                size="icon-sm"
                                className="size-7 text-[var(--console-muted)] hover:text-[var(--console-ink)]"
                                title="下移"
                                aria-label="下移规则"
                                disabled={index === subValues.name_rewrite_rules.length - 1}
                                onClick={() => moveRule(index, index + 1)}
                              >
                                <ChevronDown className="size-3.5" />
                              </Button>
                              <Button
                                type="button"
                                variant="ghost"
                                size="icon-sm"
                                className="size-7 text-[var(--console-muted)] hover:text-[var(--console-error)]"
                                title="删除"
                                aria-label="删除规则"
                                onClick={() => removeRule(index)}
                              >
                                <Trash2 className="size-3.5" />
                              </Button>
                            </div>
                          </div>
                          <FieldGroup className="um-source-rule-fields">
                            <FormField label="操作" htmlFor={`sub-rule-action-${index}`}>
                              <SimpleSelect
                                id={`sub-rule-action-${index}`}
                                value={action}
                                onValueChange={(v) => updateRule(index, { action: v as NameRewriteRule['action'] })}
                                options={[
                                  { value: 'rename', label: '节点重命名' },
                                  { value: 'exclude_protocol', label: '去除协议' },
                                  { value: 'include_node', label: '保留节点' },
                                  { value: 'exclude_node', label: '去除节点' },
                                ]}
                              />
                            </FormField>
                            <FormField label="匹配" htmlFor={`sub-rule-pattern-${index}`} error={patternError}>
                              <Input
                                id={`sub-rule-pattern-${index}`}
                                className="h-[34px]"
                                aria-label="匹配"
                                aria-invalid={Boolean(patternError)}
                                maxLength={256}
                                spellCheck={false}
                                value={rule.pattern ?? ''}
                                onChange={(e) => updateRule(index, { pattern: e.target.value })}
                              />
                            </FormField>
                            {action === 'rename' ? (
                              <FormField label="替换为" htmlFor={`sub-rule-replacement-${index}`}>
                                <Input
                                  id={`sub-rule-replacement-${index}`}
                                  className="h-[34px]"
                                  aria-label="替换为"
                                  maxLength={512}
                                  spellCheck={false}
                                  value={rule.replacement ?? ''}
                                  onChange={(e) => updateRule(index, { replacement: e.target.value })}
                                />
                              </FormField>
                            ) : null}
                          </FieldGroup>
                        </FieldSet>
                      )
                    })}
                  </FieldGroup>
                )}
              </div>
            </FieldGroup>

            <DialogFooter className="pt-2">
              <Button type="button" variant="outline" className="h-[34px] px-3 text-[13px]" onClick={() => setSubscriptionOpen(false)}>
                取消
              </Button>
              <Button type="submit" className="h-[34px] px-4 text-[13px]" loading={subscriptionSaving}>
                {editingSubscription ? '保存' : '保存并同步'}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

      {/* 节点详情弹窗 */}
      <Dialog open={!!detailNode} onOpenChange={(open) => { if (!open) closeDetailNode() }}>
        <DialogContent className="um-modal max-h-[88vh] gap-5 overflow-y-auto rounded-[var(--app-radius)] border-[var(--console-border)] bg-[var(--console-container)] p-6 sm:max-w-[600px]">
          <DialogHeader>
            <DialogTitle className="text-[15px] font-semibold">
              {detailNode ? nodeDisplayName(detailNode) : '节点详情'}
            </DialogTitle>
          </DialogHeader>
          {detailNode ? (
            <dl className="ui-kv ui-card um-detail">
              <div><dt>来源</dt><dd>{detailNode.subscription_id ? `订阅 · ${detailSubscription?.name || `#${detailNode.subscription_id}`}` : '手动添加'}</dd></div>
              <div><dt>分组</dt><dd>{detailNode.group?.trim() || '未分组'}</dd></div>
              <div><dt>协议</dt><dd>{detailNode.detail?.protocol || detailNode.protocol || protocolOf(detailNode.link || '')}</dd></div>
              <div><dt>服务器</dt><dd className="mono">{nodeAddress(detailNode) || '—'}</dd></div>
              <div>
                <dt>URI</dt>
                <dd>
                  {detailNode.detail?.uri ? (
                    <CopyableText className="um-detail-value mono" copyText={detailNode.detail.uri}>
                      {revealDetailSecrets ? detailNode.detail.uri : maskNodeURI(detailNode.detail.uri, detailNode.detail.protocol || detailNode.protocol)}
                    </CopyableText>
                  ) : <span className="faint">—</span>}
                </dd>
              </div>
              {detailParams.map(([label, value]) => {
                const masked = !revealDetailSecrets && !!value && isSensitiveDetailKey(label)
                return (
                  <div key={label}>
                    <dt>{label}</dt>
                    <dd>
                      <CopyableText className="um-detail-value mono" copyText={value}>
                        {masked ? maskSecretValue(value) : value}
                      </CopyableText>
                    </dd>
                  </div>
                )
              })}
            </dl>
          ) : null}
          <footer className={cn('flex w-full items-center gap-2 pt-1', hasDetailSecrets ? 'justify-between' : 'justify-end')}>
            {hasDetailSecrets ? (
              <Button
                size="sm"
                variant="outline"
                className="h-8 gap-1.5 px-3 text-xs"
                onClick={() => setRevealDetailSecrets((v) => !v)}
              >
                {revealDetailSecrets ? <EyeOff className="size-3.5" /> : <Eye className="size-3.5" />}
                {revealDetailSecrets ? '隐藏凭据' : '显示凭据'}
              </Button>
            ) : null}
            <Button variant="outline" className="h-[34px] px-4 text-[13px]" onClick={closeDetailNode}>关闭</Button>
          </footer>
        </DialogContent>
      </Dialog>

      {/* 自定义节点弹窗 */}
      <Dialog open={nodeOpen} onOpenChange={setNodeOpen}>
        <DialogContent className="inbound-compact max-h-[88dvh] gap-5 overflow-y-auto rounded-[var(--app-radius)] border-[var(--console-border)] bg-[var(--console-container)] p-5 sm:max-w-[600px] sm:p-6">
          <DialogHeader>
            <DialogTitle className="text-[15px] font-semibold">{editingNode ? '编辑节点' : '新增节点'}</DialogTitle>
          </DialogHeader>
          <form onSubmit={(e) => void submitNode(e)} className="fm-form inbound-compact-form">
            <Tabs value={nodeMode} onValueChange={(value) => setNodeMode(value as 'manual' | 'uri')}>
              <TabsList aria-label="节点添加方式">
                <TabsTrigger value="manual">手动配置</TabsTrigger>
                <TabsTrigger value="uri">URI 导入</TabsTrigger>
              </TabsList>
              <TabsContent value="uri" className="mt-5">
                <div className="fm-grid">
                  <FormField label="URI 链接" htmlFor="node-uri-link" error={nodeErrors.link} className="fm-full">
                    <Textarea
                      id="node-uri-link"
                      rows={3}
                      spellCheck={false}
                      value={String(nodeValues.link ?? '')}
                      aria-invalid={Boolean(nodeErrors.link)}
                      onChange={(e) => setNodeField('link', e.target.value)}
                    />
                  </FormField>
                  <FormField label="分组" htmlFor="node-uri-group" className="fm-full">
                    <GroupAutoComplete
                      id="node-uri-group"
                      value={String(nodeValues.group ?? '')}
                      onChange={(group) => setNodeField('group', group)}
                      options={groupOptions}
                    />
                  </FormField>
                </div>
              </TabsContent>
              <TabsContent value="manual" className="mt-5">
                <FormGroup title="基本">
                  <FormField label="分组" htmlFor="node-group">
                    <GroupAutoComplete
                      id="node-group"
                      value={String(nodeValues.group ?? '')}
                      onChange={(group) => setNodeField('group', group)}
                      options={groupOptions}
                    />
                  </FormField>
                  <FormField label="名称" htmlFor="node-name">
                    <Input
                      id="node-name"
                      className="h-[34px]"
                      aria-label="名称"
                      value={String(nodeValues.name ?? '')}
                      onChange={(e) => setNodeField('name', e.target.value)}
                    />
                  </FormField>
                  <FormField label="协议" htmlFor="node-protocol" error={nodeErrors.protocol}>
                    <SimpleSelect
                      id="node-protocol"
                      placeholder="选择协议"
                      value={nodeProtocol}
                      onValueChange={handleProtocolChange}
                      options={toProtocolOptions(EXTERNAL_NODE_PROTOCOL_TYPES)}
                    />
                  </FormField>
                  <FormField label="地址" htmlFor="node-address" error={nodeErrors.address}>
                    <Input
                      id="node-address"
                      className="h-[34px]"
                      aria-label="地址"
                      aria-invalid={Boolean(nodeErrors.address)}
                      value={String(nodeValues.address ?? '')}
                      onChange={(e) => setNodeField('address', e.target.value)}
                    />
                  </FormField>
                  <FormField label="端口" htmlFor="node-port" error={nodeErrors.port}>
                    <Input
                      id="node-port"
                      type="number"
                      step={1}
                      min={1}
                      max={65535}
                      className="h-[34px]"
                      aria-label="端口"
                      aria-invalid={Boolean(nodeErrors.port)}
                      value={nodeValues.port === undefined || nodeValues.port === null ? '' : String(nodeValues.port)}
                      onWheel={(e) => e.currentTarget.blur()}
                      onChange={(e) => setNodeField('port', e.target.value === '' ? null : Number(e.target.value))}
                    />
                  </FormField>

                  {HAS_UUID.includes(nodeProtocol) && (
                    <FormField label="UUID" htmlFor="node-uuid" error={nodeErrors.uuid}>
                      <Input
                        id="node-uuid"
                        className="h-[34px]"
                        aria-invalid={Boolean(nodeErrors.uuid)}
                        value={String(nodeValues.uuid ?? '')}
                        onChange={(e) => setNodeField('uuid', e.target.value)}
                      />
                    </FormField>
                  )}
                  {nodeProtocol === 'shadowsocks' && (
                    <FormField label="加密方式" htmlFor="node-ss-method">
                      <SimpleSelect
                        id="node-ss-method"
                        value={String(nodeValues.method ?? '2022-blake3-aes-128-gcm')}
                        onValueChange={(v) => setNodeField('method', v)}
                        options={SHADOWSOCKS_METHODS.map((m) => ({ value: m, label: m }))}
                      />
                    </FormField>
                  )}
                  {HAS_PASSWORD.includes(nodeProtocol) && (
                    <FormField
                      label={nodeProtocol === 'shadowsocks' ? '密码 / PSK' : '密码'}
                      htmlFor="node-password"
                      error={nodeErrors.password}
                    >
                      <PasswordInput
                        id="node-password"
                        ariaInvalid={Boolean(nodeErrors.password)}
                        value={String(nodeValues.password ?? '')}
                        onChange={(v) => setNodeField('password', v)}
                      />
                    </FormField>
                  )}
                  {HAS_AUTH.includes(nodeProtocol) && (
                    <>
                      <FormField label="用户名" htmlFor="node-username">
                        <Input
                          id="node-username"
                          className="h-[34px]"
                          autoComplete="off"
                          value={String(nodeValues.username ?? '')}
                          onChange={(e) => setNodeField('username', e.target.value)}
                        />
                      </FormField>
                      <FormField label="密码" htmlFor="node-auth-password">
                        <PasswordInput
                          id="node-auth-password"
                          autoComplete="new-password"
                          value={String(nodeValues.password ?? '')}
                          onChange={(v) => setNodeField('password', v)}
                        />
                      </FormField>
                    </>
                  )}
                  {nodeProtocol === 'vless' && (
                    <FormField label="Flow" htmlFor="node-flow">
                      <SimpleSelect
                        id="node-flow"
                        value={String(nodeValues.flow ?? '') || EMPTY_SENTINEL}
                        onValueChange={(v) => setNodeField('flow', v === EMPTY_SENTINEL ? '' : v)}
                        options={[
                          { value: EMPTY_SENTINEL, label: '无' },
                          { value: 'xtls-rprx-vision', label: 'xtls-rprx-vision' },
                        ]}
                      />
                    </FormField>
                  )}
                  {nodeProtocol === 'tuic' && (
                    <>
                      <FormField label="拥塞控制" htmlFor="node-cc">
                        <SimpleSelect
                          id="node-cc"
                          value={String(nodeValues.congestion_control ?? '')}
                          onValueChange={(v) => setNodeField('congestion_control', v)}
                          options={[
                            { value: 'cubic', label: 'cubic' },
                            { value: 'new_reno', label: 'new_reno' },
                            { value: 'bbr', label: 'bbr' },
                          ]}
                        />
                      </FormField>
                      <FormField label="UDP 中继模式" htmlFor="node-udp-relay">
                        <SimpleSelect
                          id="node-udp-relay"
                          value={String(nodeValues.udp_relay_mode ?? '')}
                          onValueChange={(v) => setNodeField('udp_relay_mode', v)}
                          options={[
                            { value: 'native', label: 'native' },
                            { value: 'quic', label: 'quic' },
                          ]}
                        />
                      </FormField>
                    </>
                  )}
                  {nodeProtocol === 'shadowsocks' && (
                    <FormField label="SIP002 Plugin" htmlFor="node-ss-plugin" className="fm-full">
                      <Input
                        id="node-ss-plugin"
                        className="h-[34px]"
                        value={String(nodeValues.ss_plugin ?? '')}
                        onChange={(e) => setNodeField('ss_plugin', e.target.value)}
                      />
                    </FormField>
                  )}
                  {nodeProtocol === 'anytls' && (
                    <div className="fm-switches">
                      <div className="fm-switch flex items-center gap-2">
                        <Switch
                          id="node-udp-over-stream"
                          checked={Boolean(nodeValues.udp_over_stream)}
                          onCheckedChange={(checked) => setNodeField('udp_over_stream', checked)}
                        />
                        <Label htmlFor="node-udp-over-stream" className="text-xs text-[var(--console-muted)]">UDP over Stream</Label>
                      </div>
                    </div>
                  )}

                  {nodeProtocol === 'snell' && (
                    <>
                      <FormField label="密码" htmlFor="node-psk" error={nodeErrors.psk}>
                        <Input
                          id="node-psk"
                          className="h-[34px]"
                          aria-invalid={Boolean(nodeErrors.psk)}
                          value={String(nodeValues.psk ?? '')}
                          onChange={(e) => setNodeField('psk', e.target.value)}
                        />
                      </FormField>
                      <FormField label="版本" htmlFor="node-snell-version">
                        <SimpleSelect
                          id="node-snell-version"
                          value={String(nodeSnellVersion)}
                          onValueChange={(v) => setNodeField('snell_version', Number(v))}
                          options={[
                            { value: '4', label: 'v4' },
                            { value: '5', label: 'v5' },
                            { value: '6', label: 'v6' },
                          ]}
                        />
                      </FormField>
                      {nodeSnellVersion === 6 ? (
                        <FormField label="模式" htmlFor="node-snell-mode">
                          <SimpleSelect
                            id="node-snell-mode"
                            value={String(nodeValues.snell_mode ?? '') || EMPTY_SENTINEL}
                            onValueChange={(v) => setNodeField('snell_mode', v === EMPTY_SENTINEL ? '' : v)}
                            options={[
                              { value: EMPTY_SENTINEL, label: '不指定' },
                              { value: 'unshaped', label: 'unshaped' },
                              { value: 'unsafe-raw', label: 'unsafe-raw' },
                            ]}
                          />
                        </FormField>
                      ) : (
                        <>
                          <FormField label="混淆" htmlFor="node-snell-obfs">
                            <SimpleSelect
                              id="node-snell-obfs"
                              value={nodeSnellObfsMode}
                              onValueChange={(v) => setNodeField('snell_obfs_mode', v)}
                              options={[
                                { value: 'none', label: '无' },
                                { value: 'http', label: 'http' },
                                { value: 'tls', label: 'tls' },
                              ]}
                            />
                          </FormField>
                          {(nodeSnellObfsMode === 'http' || nodeSnellObfsMode === 'tls') && (
                            <FormField label="混淆 Host" htmlFor="node-snell-obfs-host">
                              <Input
                                id="node-snell-obfs-host"
                                className="h-[34px]"
                                value={String(nodeValues.snell_obfs_host ?? '')}
                                onChange={(e) => setNodeField('snell_obfs_host', e.target.value)}
                              />
                            </FormField>
                          )}
                        </>
                      )}
                    </>
                  )}
                </FormGroup>

                {HAS_TLS.includes(nodeProtocol) && (
                  <FormGroup title="TLS">
                    <FormField label="TLS 模式" htmlFor="node-tls-mode">
                      <SimpleSelect
                        id="node-tls-mode"
                        value={nodeTLSMode}
                        onValueChange={(v) => setNodeField('tls_mode', v)}
                        options={
                          nodeProtocol === 'trojan'
                            ? [
                                { value: 'tls', label: 'TLS' },
                                { value: 'reality', label: 'REALITY' },
                              ]
                            : TLS_REALITY.includes(nodeProtocol)
                              ? [
                                  { value: 'none', label: '无' },
                                  { value: 'tls', label: 'TLS' },
                                  { value: 'reality', label: 'REALITY' },
                                ]
                              : nodeProtocol === 'http'
                                ? [
                                    { value: 'none', label: '无' },
                                    { value: 'tls', label: 'TLS' },
                                  ]
                                : [
                                    { value: 'tls', label: 'TLS' },
                                  ]
                        }
                      />
                    </FormField>
                    <FormField label="SNI" htmlFor="node-sni">
                      <Input
                        id="node-sni"
                        className="h-[34px]"
                        value={String(nodeValues.sni ?? '')}
                        onChange={(e) => setNodeField('sni', e.target.value)}
                      />
                    </FormField>
                    {(nodeProtocol === 'vless' || nodeProtocol === 'vmess' || nodeProtocol === 'trojan' || nodeProtocol === 'http') && (
                      <>
                        <FormField label="ALPN" htmlFor="node-alpn">
                          <Input
                            id="node-alpn"
                            className="h-[34px]"
                            value={String(nodeValues.alpn ?? '')}
                            onChange={(e) => setNodeField('alpn', e.target.value)}
                          />
                        </FormField>
                        <FormField label="uTLS 指纹" htmlFor="node-fingerprint">
                          <SimpleSelect
                            id="node-fingerprint"
                            value={String(nodeValues.fingerprint ?? '')}
                            onValueChange={(v) => setNodeField('fingerprint', v)}
                            options={['chrome', 'firefox', 'safari', 'ios', 'random', 'randomized'].map((v) => ({ value: v, label: v }))}
                          />
                        </FormField>
                      </>
                    )}
                    {nodeTLSMode === 'reality' && (
                      <>
                        <FormField label="REALITY 公钥" htmlFor="node-pbk" error={nodeErrors.pbk}>
                          <Input
                            id="node-pbk"
                            className="h-[34px]"
                            aria-invalid={Boolean(nodeErrors.pbk)}
                            value={String(nodeValues.pbk ?? '')}
                            onChange={(e) => setNodeField('pbk', e.target.value)}
                          />
                        </FormField>
                        <FormField label="REALITY Short ID" htmlFor="node-sid">
                          <Input
                            id="node-sid"
                            className="h-[34px]"
                            value={String(nodeValues.sid ?? '')}
                            onChange={(e) => setNodeField('sid', e.target.value)}
                          />
                        </FormField>
                      </>
                    )}
                    {nodeTLSMode === 'tls' && (
                      <div className="fm-switches">
                        <div className="fm-switch flex items-center gap-2">
                          <Switch
                            id="node-insecure"
                            checked={Boolean(nodeValues.insecure)}
                            onCheckedChange={(checked) => setNodeField('insecure', checked)}
                          />
                          <Label htmlFor="node-insecure" className="text-xs text-[var(--console-muted)]">跳过证书校验</Label>
                        </div>
                      </div>
                    )}
                  </FormGroup>
                )}

                {HAS_TRANSPORT.includes(nodeProtocol) && (
                  <FormGroup title="传输">
                    <FormField label="传输协议" htmlFor="node-transport">
                      <SimpleSelect
                        id="node-transport"
                        value={nodeTransport}
                        onValueChange={(v) => setNodeField('transport', v)}
                        options={[
                          { value: 'tcp', label: 'TCP' },
                          { value: 'ws', label: 'WebSocket' },
                          { value: 'httpupgrade', label: 'HTTPUpgrade' },
                        ]}
                      />
                    </FormField>
                    {(nodeTransport === 'ws' || nodeTransport === 'httpupgrade') && (
                      <>
                        <FormField label="传输路径" htmlFor="node-path" style={{ gridColumnStart: 1 }}>
                          <Input
                            id="node-path"
                            className="h-[34px]"
                            value={String(nodeValues.path ?? '')}
                            onChange={(e) => setNodeField('path', e.target.value)}
                          />
                        </FormField>
                        <FormField label="Host 头" htmlFor="node-host">
                          <Input
                            id="node-host"
                            className="h-[34px]"
                            value={String(nodeValues.host ?? '')}
                            onChange={(e) => setNodeField('host', e.target.value)}
                          />
                        </FormField>
                      </>
                    )}
                  </FormGroup>
                )}

                {HAS_BANDWIDTH.includes(nodeProtocol) && (
                  <FormGroup title="混淆与带宽">
                    <FormField label="混淆类型" htmlFor="node-obfs">
                      <SimpleSelect
                        id="node-obfs"
                        value={nodeObfsType || EMPTY_SENTINEL}
                        onValueChange={(v) => setNodeField('obfs', v === EMPTY_SENTINEL ? '' : v)}
                        options={[
                          { value: EMPTY_SENTINEL, label: '无' },
                          { value: 'salamander', label: 'salamander' },
                          ...(nodeProtocol === 'hysteria2' ? [{ value: 'gecko', label: 'gecko' }] : []),
                        ]}
                      />
                    </FormField>
                    <FormField label="混淆密码" htmlFor="node-obfs-password">
                      <PasswordInput
                        id="node-obfs-password"
                        value={String(nodeValues.obfs_password ?? '')}
                        onChange={(v) => setNodeField('obfs_password', v)}
                      />
                    </FormField>
                    {nodeProtocol === 'hysteria2' && nodeObfsType === 'gecko' && (
                      <>
                        <FormField label="最小包大小" htmlFor="node-gecko-min">
                          <Input
                            id="node-gecko-min"
                            type="number"
                            step={1}
                            min={512}
                            className="h-[34px]"
                            value={nodeValues.gecko_min_packet_size === undefined || nodeValues.gecko_min_packet_size === null ? '' : String(nodeValues.gecko_min_packet_size)}
                            onWheel={(e) => e.currentTarget.blur()}
                            onChange={(e) => setNodeField('gecko_min_packet_size', e.target.value === '' ? null : Number(e.target.value))}
                          />
                        </FormField>
                        <FormField label="最大包大小" htmlFor="node-gecko-max">
                          <Input
                            id="node-gecko-max"
                            type="number"
                            step={1}
                            min={512}
                            className="h-[34px]"
                            value={nodeValues.gecko_max_packet_size === undefined || nodeValues.gecko_max_packet_size === null ? '' : String(nodeValues.gecko_max_packet_size)}
                            onWheel={(e) => e.currentTarget.blur()}
                            onChange={(e) => setNodeField('gecko_max_packet_size', e.target.value === '' ? null : Number(e.target.value))}
                          />
                        </FormField>
                      </>
                    )}
                    <FormField label="上行 Mbps" htmlFor="node-up-mbps">
                      <Input
                        id="node-up-mbps"
                        type="number"
                        step={1}
                        min={1}
                        className="h-[34px]"
                        value={nodeValues.up_mbps === undefined || nodeValues.up_mbps === null ? '' : String(nodeValues.up_mbps)}
                        onWheel={(e) => e.currentTarget.blur()}
                        onChange={(e) => setNodeField('up_mbps', e.target.value === '' ? null : Number(e.target.value))}
                      />
                    </FormField>
                    <FormField label="下行 Mbps" htmlFor="node-down-mbps">
                      <Input
                        id="node-down-mbps"
                        type="number"
                        step={1}
                        min={1}
                        className="h-[34px]"
                        value={nodeValues.down_mbps === undefined || nodeValues.down_mbps === null ? '' : String(nodeValues.down_mbps)}
                        onWheel={(e) => e.currentTarget.blur()}
                        onChange={(e) => setNodeField('down_mbps', e.target.value === '' ? null : Number(e.target.value))}
                      />
                    </FormField>
                  </FormGroup>
                )}
              </TabsContent>
            </Tabs>

            <DialogFooter className="pt-4">
              <Button type="button" variant="outline" className="h-[34px] px-3 text-[13px]" onClick={() => setNodeOpen(false)}>
                取消
              </Button>
              <Button type="submit" className="h-[34px] px-4 text-[13px]" loading={nodeSaving}>
                保存
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

      {/* 删除订阅确认 */}
      <AlertDialog open={Boolean(deletingSub)} onOpenChange={(open) => { if (!open) setDeletingSub(null) }}>
        <AlertDialogContent className="rounded-[var(--app-radius)] border-[var(--console-border)] bg-[var(--console-container)]">
          <AlertDialogHeader>
            <AlertDialogTitle>删除订阅</AlertDialogTitle>
            <AlertDialogDescription>
              {deletingSub ? `确认删除「${deletingSub.name}」？将同时删除其下 ${deletingSub.node_count} 个节点。` : ''}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel disabled={deletingBusy}>取消</AlertDialogCancel>
            <AlertDialogAction
              variant="destructive"
              disabled={deletingBusy}
              onClick={(e) => {
                e.preventDefault()
                void confirmDeleteSubscription()
              }}
            >
              删除
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>

      {/* 删除节点确认 */}
      <AlertDialog open={Boolean(deletingNode)} onOpenChange={(open) => { if (!open) setDeletingNode(null) }}>
        <AlertDialogContent className="rounded-[var(--app-radius)] border-[var(--console-border)] bg-[var(--console-container)]">
          <AlertDialogHeader>
            <AlertDialogTitle>删除节点</AlertDialogTitle>
            <AlertDialogDescription>
              {deletingNode ? `确认删除「${deletingNodeLabel}」？` : ''}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel disabled={deletingBusy}>取消</AlertDialogCancel>
            <AlertDialogAction
              variant="destructive"
              disabled={deletingBusy}
              onClick={(e) => {
                e.preventDefault()
                void confirmDeleteNode()
              }}
            >
              删除
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </>
  )
}
