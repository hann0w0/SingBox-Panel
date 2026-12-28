import { useEffect, useRef, useState } from 'react'
import { Check, ChevronsUpDown, Copy, Eye, EyeOff } from 'lucide-react'
import { Button } from '../../../components/ui/button'
import {
  Command,
  CommandEmpty,
  CommandInput,
  CommandItem,
  CommandList,
} from '../../../components/ui/command'
import {
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '../../../components/ui/dialog'
import { Popover, PopoverContent, PopoverTrigger } from '../../../components/ui/popover'
import { message } from '../../../components/ui/toast'
import { Tooltip, TooltipContent, TooltipTrigger } from '../../../components/ui/tooltip'
import type { NodeFormats } from '../../../lib/api'
import { errMsg, getNodeFormats } from '../../../lib/api'
import { RequestState } from '../../../components/RequestState'
import { cn, copyToClipboard } from '../../../lib/util'
import '../../../styles/forms.css'

export function NodeFormatsExportModal({ serverId, open, onCancel }: { serverId: number; open: boolean; onCancel: () => void }) {
  return (
    <Dialog open={open} onOpenChange={(next) => { if (!next) onCancel() }}>
      <DialogContent className="fm-modal gap-4 rounded-[var(--app-radius)] border-[var(--console-border)] bg-[var(--console-container)] p-4 sm:max-w-[800px] sm:gap-5 sm:p-6">
        <DialogHeader>
          <DialogTitle className="text-[15px] font-semibold">导出节点</DialogTitle>
        </DialogHeader>
        {open && <NodeExportSession key={serverId} serverId={serverId} />}
      </DialogContent>
    </Dialog>
  )
}

const SENSITIVE_DETAIL_KEYS = new Set(['UUID', '密码', 'Obfs密码', 'PSK', '认证', '公钥', 'Short ID'])

function CopyableValue({ display, copyText }: { display: string; copyText?: string }) {
  const [copied, setCopied] = useState(false)
  const timerRef = useRef<number | null>(null)
  useEffect(() => () => {
    if (timerRef.current !== null) window.clearTimeout(timerRef.current)
  }, [])

  const target = copyText ?? display
  const handleCopy = () => {
    if (!target || target === '—') return
    copyToClipboard(target)
      .then(() => {
        setCopied(true)
        message.success('已复制')
        if (timerRef.current !== null) window.clearTimeout(timerRef.current)
        timerRef.current = window.setTimeout(() => {
          timerRef.current = null
          setCopied(false)
        }, 1500)
      })
      .catch(() => message.error('复制失败'))
  }

  return (
    <span className="inline-flex items-center gap-1.5 break-all">
      <span>{display}</span>
      {target && target !== '—' && (
        <button
          type="button"
          className="inline-flex size-5 shrink-0 items-center justify-center rounded text-[var(--console-muted)] transition-colors hover:bg-[var(--console-surface)] hover:text-[var(--console-ink)]"
          aria-label="复制"
          onClick={handleCopy}
        >
          {copied ? <Check className="size-3.5 text-[var(--console-success)]" /> : <Copy className="size-3.5" />}
        </button>
      )}
    </span>
  )
}

function NodeExportSession({ serverId }: { serverId: number }) {
  const [userId, setUserId] = useState(0)
  const [pickerOpen, setPickerOpen] = useState(false)
  const [data, setData] = useState<NodeFormats | null>(null)
  const [users, setUsers] = useState<NodeFormats['users']>([])
  const [multiCount, setMultiCount] = useState(0)
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState<string | null>(null)
  const [attempt, setAttempt] = useState(0)

  useEffect(() => {
    const controller = new AbortController()
    setLoading(true)
    setError(null)
    setData(null)
    getNodeFormats(serverId, controller.signal, userId || undefined)
      .then((next) => {
        if (controller.signal.aborted) return
        setData(next)
        setUsers(next.users)
        setMultiCount(next.multi_user_count)
      })
      .catch((cause) => { if (!controller.signal.aborted) setError(errMsg(cause)) })
      .finally(() => { if (!controller.signal.aborted) setLoading(false) })
    return () => controller.abort()
  }, [serverId, userId, attempt])

  const userOptions = [
    { value: 0, label: '选择用户以导出多用户节点' },
    ...users.map((user) => ({ value: user.id, label: user.email })),
  ]
  const selectedLabel = userOptions.find((opt) => opt.value === userId)?.label ?? '选择用户以导出多用户节点'

  // Never show the previous account's credentials while its replacement loads.
  const current = data?.user_id === userId ? data : null
  return (
    <>
      {multiCount > 0 && (
        <div className="fm-export-user">
          <Popover open={pickerOpen} onOpenChange={setPickerOpen}>
            <PopoverTrigger asChild>
              <Button
                type="button"
                variant="outline"
                role="combobox"
                aria-label="多用户凭证"
                aria-expanded={pickerOpen}
                className="h-[34px] w-full justify-between px-3 font-normal"
              >
                <span className="truncate">{selectedLabel}</span>
                <ChevronsUpDown className="size-3.5 shrink-0 opacity-50" />
              </Button>
            </PopoverTrigger>
            <PopoverContent align="start" className="w-[var(--radix-popover-trigger-width)] p-0">
              <Command>
                <CommandInput placeholder="搜索用户…" />
                <CommandList>
                  <CommandEmpty>没有匹配项</CommandEmpty>
                  {userOptions.map((opt) => (
                    <CommandItem
                      key={opt.value}
                      value={opt.label}
                      onSelect={() => {
                        setUserId(opt.value)
                        setPickerOpen(false)
                      }}
                    >
                      <Check className={cn('size-3.5', userId === opt.value ? 'opacity-100' : 'opacity-0')} />
                      <span>{opt.label}</span>
                    </CommandItem>
                  ))}
                </CommandList>
              </Command>
            </PopoverContent>
          </Popover>
          {!users.length && <p className="muted">暂无可用的授权用户，请先在用户页分配此服务器的多用户入站。</p>}
        </div>
      )}
      <RequestState loading={loading} error={error} hasData={!!current} onRetry={() => setAttempt((value) => value + 1)}>
        {current && <NodeFormatsModalContent key={userId} data={current} />}
      </RequestState>
    </>
  )
}

export function NodeFormatsModalContent({ data }: { data: NodeFormats }) {
  const [copiedKey, setCopiedKey] = useState<string | null>(null)
  const [detailItem, setDetailItem] = useState<NodeFormats['items'][number] | null>(null)
  const [revealSecrets, setRevealSecrets] = useState(false)
  const copiedTimerRef = useRef<number | null>(null)
  const mountedRef = useRef(true)

  useEffect(() => {
    mountedRef.current = true
    return () => {
      mountedRef.current = false
      if (copiedTimerRef.current !== null) window.clearTimeout(copiedTimerRef.current)
    }
  }, [])

  const copy = (text: string, key: string, label: string) => {
    if (!text) return
    copyToClipboard(text)
      .then(() => {
        if (!mountedRef.current) return
        setCopiedKey(key)
        message.success(`已复制 ${label}`)
        if (copiedTimerRef.current !== null) window.clearTimeout(copiedTimerRef.current)
        copiedTimerRef.current = window.setTimeout(() => {
          copiedTimerRef.current = null
          setCopiedKey(null)
        }, 1800)
      })
      .catch(() => message.error('复制失败，请手动选择内容'))
  }

  const items = data.items || []
  const detailParams = Object.entries(detailItem?.params || {}).filter(([key]) => !['服务器', '端口', '协议'].includes(key))
  return (
    <>
      {!items.length ? (
        <div className="ui-empty">{data.multi_user_count > 0 && !data.user_id ? '选择已授权用户后可导出多用户节点' : '暂无可导出的节点'}</div>
      ) : (
        <ul className="fm-nodes">
          {items.map((item, index) => {
            const displayTag = item.tag || item.name || ''
            const buttons = [
              { key: `uri-${index}`, label: 'URI', value: item.uri },
              { key: `clash-${index}`, label: 'Clash', value: item.clash },
              { key: `surge-${index}`, label: 'Surge', value: item.surge },
            ]
            return (
              <li className="fm-node" key={`${displayTag}-${index}`}>
                <div className="fm-node-main">
                  <span className="fm-node-name">{displayTag}</span>
                  {item.type && <span className="ui-tag">{item.type}</span>}
                  {item.server ? <span className="fm-node-addr mono">{item.server.includes(':') ? `[${item.server}]` : item.server}:{item.port}</span> : null}
                </div>
                <div className="fm-node-actions">
                  <Button
                    variant="ghost"
                    size="sm"
                    className="fm-node-detail-btn h-7 gap-1 px-2 text-xs text-[var(--console-muted)] hover:text-[var(--console-ink)]"
                    aria-label={`查看 ${displayTag} 详情`}
                    onClick={() => setDetailItem(item)}
                  >
                    <Eye className="size-3.5" />
                    详情
                  </Button>
                  {buttons.map((button) => button.value ? (
                    <Button
                      key={button.key}
                      variant="outline"
                      size="sm"
                      className={cn('h-7 gap-1 px-2.5 text-xs', copiedKey === button.key && 'is-copied')}
                      aria-label={`复制 ${displayTag} ${button.label}`}
                      onClick={() => copy(button.value, button.key, `${displayTag} ${button.label}`)}
                    >
                      {copiedKey === button.key ? <Check className="size-3.5" /> : <Copy className="size-3.5" />}
                      {button.label}
                    </Button>
                  ) : (
                    <Tooltip key={button.key}>
                      <TooltipTrigger asChild>
                        <span className="fm-node-copy-disabled inline-flex">
                          <Button variant="outline" size="sm" className="h-7 w-full gap-1 px-2.5 text-xs" disabled>
                            <Copy className="size-3.5" />
                            {button.label}
                          </Button>
                        </span>
                      </TooltipTrigger>
                      <TooltipContent>{`${button.label} 不支持该协议`}</TooltipContent>
                    </Tooltip>
                  ))}
                </div>
              </li>
            )
          })}
        </ul>
      )}

      <Dialog
        open={!!detailItem}
        onOpenChange={(next) => {
          if (!next) {
            setDetailItem(null)
            setRevealSecrets(false)
          }
        }}
      >
        <DialogContent className="fm-modal gap-5 rounded-[var(--app-radius)] border-[var(--console-border)] bg-[var(--console-container)] p-6 sm:max-w-[640px]">
          <DialogHeader>
            <DialogTitle className="text-[15px] font-semibold">
              {detailItem?.tag || detailItem?.name || '节点详情'}
            </DialogTitle>
          </DialogHeader>
          {detailItem && (
            <div className="fm-kv">
              <dl className="ui-kv">
                <div><dt>地址</dt><dd><CopyableValue display={detailItem.server || '—'} /></dd></div>
                <div><dt>端口</dt><dd><CopyableValue display={String(detailItem.port)} /></dd></div>
                <div><dt>协议</dt><dd><span className="ui-tag">{detailItem.type}</span></dd></div>
                {detailParams.map(([key, value]) => {
                  const masked = !revealSecrets && !!value && SENSITIVE_DETAIL_KEYS.has(key)
                  return (
                    <div key={key}>
                      <dt>{key}</dt>
                      <dd><CopyableValue display={masked ? '••••••••' : (value || '—')} copyText={value} /></dd>
                    </div>
                  )
                })}
              </dl>
            </div>
          )}
          <DialogFooter className="w-full justify-between">
            <Button
              variant="outline"
              size="sm"
              onClick={() => setRevealSecrets((v) => !v)}
            >
              {revealSecrets ? <EyeOff className="size-3.5" /> : <Eye className="size-3.5" />}
              {revealSecrets ? '隐藏凭据' : '显示凭据'}
            </Button>
            <Button variant="outline" onClick={() => { setDetailItem(null); setRevealSecrets(false) }}>关闭</Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </>
  )
}
