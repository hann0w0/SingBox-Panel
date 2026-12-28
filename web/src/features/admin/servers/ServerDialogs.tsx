import { useEffect, useRef, useState, type ReactNode } from 'react'
import { JsonCodeEditor } from '../../../components/JsonCodeEditor'
import { Button } from '../../../components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '../../../components/ui/dialog'
import { Label } from '../../../components/ui/label'
import { Popover, PopoverContent, PopoverTrigger } from '../../../components/ui/popover'
import { Segmented } from '../../../components/ui/segmented'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '../../../components/ui/select'
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '../../../components/ui/table'
import { getSingboxReleases, type ImportSummary, type SingboxReleases } from '../../../lib/api'
import '../../../styles/forms.css'

const LATEST_VERSION_SENTINEL = '__latest__'

type CompatForm = {
  setFieldsValue?: (values: Record<string, unknown>) => void
}

function PreviewGroup({ title, count, children }: { title: string; count: ReactNode; children: ReactNode }) {
  return (
    <section className="fm-group">
      <h3 className="fm-group-title">{title}<small>{count}</small></h3>
      {children}
    </section>
  )
}

export function ImportPreviewModal({
  open, loading, summary, onCancel, onConfirm,
}: {
  open: boolean
  loading: boolean
  summary: ImportSummary | null
  onCancel: () => void
  onConfirm: () => void
}) {
  const inbounds = summary?.inbounds || []
  const outbounds = summary?.outbounds || []
  const rules = summary?.rules || []

  return (
    <Dialog open={open} onOpenChange={(next) => { if (!next && !loading) onCancel() }}>
      <DialogContent className="fm-modal gap-5 rounded-[var(--app-radius)] border-[var(--console-border)] bg-[var(--console-container)] p-6 sm:max-w-[800px]">
        <DialogHeader>
          <DialogTitle className="text-[15px] font-semibold">导入服务器配置</DialogTitle>
        </DialogHeader>
        {summary && (
          <div className="fm-preview">
            <PreviewGroup title="入站" count={inbounds.length}>
              <div className="overflow-hidden rounded-[var(--app-radius-pop)] border border-[var(--console-border)]">
                <Table>
                  <TableHeader>
                    <TableRow className="border-b border-[var(--console-border)] bg-[var(--console-surface)] hover:bg-[var(--console-surface)]">
                      <TableHead className="h-9 px-3 text-xs font-medium text-[var(--console-muted)]">标签</TableHead>
                      <TableHead className="h-9 px-3 text-xs font-medium text-[var(--console-muted)]">协议</TableHead>
                      <TableHead className="h-9 px-3 text-xs font-medium text-[var(--console-muted)]">端口</TableHead>
                      <TableHead className="h-9 px-3 text-xs font-medium text-[var(--console-muted)]">模式</TableHead>
                    </TableRow>
                  </TableHeader>
                  <TableBody>
                    {inbounds.length === 0 ? (
                      <TableRow className="hover:bg-transparent">
                        <TableCell colSpan={4} className="h-14 text-center text-xs text-[var(--console-faint)]">暂无入站</TableCell>
                      </TableRow>
                    ) : inbounds.map((row) => (
                      <TableRow key={row.tag} className="border-b border-[var(--console-border)] last:border-0">
                        <TableCell className="px-3 py-2 text-[13px]">{row.tag}</TableCell>
                        <TableCell className="px-3 py-2"><span className="ui-tag">{row.type}</span></TableCell>
                        <TableCell className="px-3 py-2"><span className="mono">{row.listen_port}</span></TableCell>
                        <TableCell className="px-3 py-2 text-[13px]">
                          {row.single_user
                            ? <span className="muted">单用户</span>
                            : <span>多用户 <span className="mono">{row.users}</span></span>}
                        </TableCell>
                      </TableRow>
                    ))}
                  </TableBody>
                </Table>
              </div>
            </PreviewGroup>
            <PreviewGroup title="出站" count={outbounds.length}>
              <div className="overflow-hidden rounded-[var(--app-radius-pop)] border border-[var(--console-border)]">
                <Table>
                  <TableHeader>
                    <TableRow className="border-b border-[var(--console-border)] bg-[var(--console-surface)] hover:bg-[var(--console-surface)]">
                      <TableHead className="h-9 px-3 text-xs font-medium text-[var(--console-muted)]">标签</TableHead>
                      <TableHead className="h-9 px-3 text-xs font-medium text-[var(--console-muted)]">类型</TableHead>
                      <TableHead className="h-9 px-3 text-xs font-medium text-[var(--console-muted)]">目标地址</TableHead>
                    </TableRow>
                  </TableHeader>
                  <TableBody>
                    {outbounds.length === 0 ? (
                      <TableRow className="hover:bg-transparent">
                        <TableCell colSpan={3} className="h-14 text-center text-xs text-[var(--console-faint)]">暂无出站</TableCell>
                      </TableRow>
                    ) : outbounds.map((row) => (
                      <TableRow key={row.tag} className="border-b border-[var(--console-border)] last:border-0">
                        <TableCell className="px-3 py-2 text-[13px]">{row.tag}</TableCell>
                        <TableCell className="px-3 py-2"><span className="ui-tag">{row.type}</span></TableCell>
                        <TableCell className="px-3 py-2"><span className="mono">{row.info}</span></TableCell>
                      </TableRow>
                    ))}
                  </TableBody>
                </Table>
              </div>
            </PreviewGroup>
            <PreviewGroup title="分流规则" count={rules.length}>
              <div className="overflow-hidden rounded-[var(--app-radius-pop)] border border-[var(--console-border)]">
                <Table>
                  <TableHeader>
                    <TableRow className="border-b border-[var(--console-border)] bg-[var(--console-surface)] hover:bg-[var(--console-surface)]">
                      <TableHead className="h-9 px-3 text-xs font-medium text-[var(--console-muted)]">匹配入站</TableHead>
                      <TableHead className="h-9 px-3 text-xs font-medium text-[var(--console-muted)]">其它匹配</TableHead>
                      <TableHead className="h-9 px-3 text-xs font-medium text-[var(--console-muted)]">出站</TableHead>
                    </TableRow>
                  </TableHeader>
                  <TableBody>
                    {rules.length === 0 ? (
                      <TableRow className="hover:bg-transparent">
                        <TableCell colSpan={3} className="h-14 text-center text-xs text-[var(--console-faint)]">暂无分流规则</TableCell>
                      </TableRow>
                    ) : rules.map((row, index) => (
                      <TableRow key={index} className="border-b border-[var(--console-border)] last:border-0">
                        <TableCell className="px-3 py-2 text-[13px]">
                          {row.inbound?.length ? row.inbound.join(', ') : <span className="faint">不限</span>}
                        </TableCell>
                        <TableCell className="px-3 py-2 text-[13px]">
                          {row.info || <span className="faint">—</span>}
                        </TableCell>
                        <TableCell className="px-3 py-2"><span className="mono">{row.outbound}</span></TableCell>
                      </TableRow>
                    ))}
                  </TableBody>
                </Table>
              </div>
            </PreviewGroup>
            <div className="fm-preview-final">默认出站<span className="ui-tag mono">{summary.final}</span></div>
            {!!summary.skipped?.length && (
              <div className="fm-preview-skipped">
                以下内容不会转为表单，仅保存在原始配置中：
                <ul>{summary.skipped.map((item) => <li key={item}>{item}</li>)}</ul>
              </div>
            )}
          </div>
        )}
        <DialogFooter>
          <Button variant="outline" disabled={loading} onClick={onCancel}>取消</Button>
          <Button loading={loading} onClick={onConfirm}>确认导入</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}

export function ConfigEditorModal({
  open, loading, saving, preview = false, hasOverlay = false, resetting = false, text, onText, onCancel, onSave, onResetOverlay,
}: {
  open: boolean
  loading: boolean
  saving: boolean
  preview?: boolean
  hasOverlay?: boolean
  resetting?: boolean
  text: string
  onText: (value: string) => void
  onCancel: () => void
  onSave: () => void
  onResetOverlay?: () => void
}) {
  const [resetConfirmOpen, setResetConfirmOpen] = useState(false)
  const initialTextRef = useRef(text)
  const readyRef = useRef(false)
  useEffect(() => {
    if (!open) {
      readyRef.current = false
      setResetConfirmOpen(false)
      return
    }
    if (!loading && !readyRef.current) {
      readyRef.current = true
      initialTextRef.current = text
    }
  }, [open, loading, text])
  const isDirty = !preview && !loading && text !== initialTextRef.current
  const busy = saving || resetting

  const resetBtn = hasOverlay && onResetOverlay ? (
    <Popover open={resetConfirmOpen} onOpenChange={setResetConfirmOpen}>
      <PopoverTrigger asChild>
        <Button variant="outline" disabled={loading || busy} loading={resetting}>重置为面板生成</Button>
      </PopoverTrigger>
      <PopoverContent align="start" className="w-80 space-y-3 p-3.5">
        <div className="space-y-1">
          <div className="text-[13px] font-medium">重置为面板生成配置？</div>
          <p className="text-xs leading-relaxed text-[var(--console-muted)]">
            将清除导入或手动编辑保留的额外字段，按当前面板表单重新生成配置。
          </p>
        </div>
        <div className="flex justify-end gap-2">
          <Button variant="outline" size="sm" onClick={() => setResetConfirmOpen(false)}>取消</Button>
          <Button
            size="sm"
            onClick={() => {
              setResetConfirmOpen(false)
              onResetOverlay()
            }}
          >
            确认重置
          </Button>
        </div>
      </PopoverContent>
    </Popover>
  ) : null

  return (
    <Dialog open={open} onOpenChange={(next) => { if (!next && !busy) onCancel() }}>
      <DialogContent
        className="fm-modal gap-5 rounded-[var(--app-radius)] border-[var(--console-border)] bg-[var(--console-container)] p-6 sm:max-w-[800px]"
        onPointerDownOutside={(e) => { if (busy || isDirty) e.preventDefault() }}
        onInteractOutside={(e) => { if (busy || isDirty) e.preventDefault() }}
      >
        <DialogHeader>
          <DialogTitle className="text-[15px] font-semibold">
            {preview ? '配置预览（未下发）' : '编辑配置'}
          </DialogTitle>
        </DialogHeader>
        {loading ? (
          <div className="fm-loading">读取中…</div>
        ) : (
          <JsonCodeEditor
            ariaLabel="config.json"
            value={text}
            readOnly={preview}
            disabled={busy}
            onChange={onText}
          />
        )}
        <DialogFooter className={resetBtn ? 'w-full sm:justify-between' : undefined}>
          {resetBtn ? <div>{resetBtn}</div> : null}
          <div className="flex justify-end gap-2">
            {preview ? (
              <Button variant="outline" onClick={onCancel} disabled={busy}>关闭</Button>
            ) : (
              <>
                <Button variant="outline" onClick={onCancel} disabled={busy}>取消</Button>
                <Button onClick={onSave} disabled={loading || busy} loading={saving}>校验并下发</Button>
              </>
            )}
          </div>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}

export function InstallSingboxModal({
  open, form, onCancel, onConfirm, title = '安装 / 升级 sing-box', okText = '开始安装',
}: {
  open: boolean
  form?: CompatForm
  onCancel: () => void
  onConfirm: (values: { channel: string; version: string }) => void
  title?: string
  okText?: string
}) {
  const [channel, setChannel] = useState<'stable' | 'beta'>('stable')
  const [version, setVersion] = useState('')
  const [releases, setReleases] = useState<SingboxReleases | null>(null)
  const [loadingReleases, setLoadingReleases] = useState(false)

  useEffect(() => {
    if (!open) return
    form?.setFieldsValue?.({ channel, version })
  }, [open, channel, version, form])

  useEffect(() => {
    if (!open) return
    const controller = new AbortController()
    setLoadingReleases(true)
    getSingboxReleases(controller.signal)
      .then((data) => {
        if (!controller.signal.aborted) setReleases(data)
      })
      .catch(() => {})
      .finally(() => {
        if (!controller.signal.aborted) setLoadingReleases(false)
      })
    return () => controller.abort()
  }, [open])

  const trackLatest = channel === 'beta' ? releases?.beta : releases?.stable
  const trackVersions = channel === 'beta' ? (releases?.beta_versions ?? []) : (releases?.stable_versions ?? [])
  const versionOptions = [
    { value: LATEST_VERSION_SENTINEL, label: trackLatest ? `最新 (${trackLatest})` : '最新' },
    ...trackVersions.map((v) => ({ value: v, label: v })),
  ]
  const currentVersionValue = version || LATEST_VERSION_SENTINEL
  const selectedVersionLabel = versionOptions.find((opt) => opt.value === currentVersionValue)?.label ?? (trackLatest ? `最新 (${trackLatest})` : '最新')

  const handleConfirm = () => {
    const values = { channel, version }
    form?.setFieldsValue?.(values)
    onConfirm(values)
  }

  return (
    <Dialog open={open} onOpenChange={(next) => { if (!next) onCancel() }}>
      <DialogContent className="fm-modal gap-5 rounded-[var(--app-radius)] border-[var(--console-border)] bg-[var(--console-container)] p-6 sm:max-w-[480px]">
        <DialogHeader>
          <DialogTitle className="text-[15px] font-semibold">{title}</DialogTitle>
        </DialogHeader>
        <div className="fm-form space-y-4 pt-1">
          <div className="space-y-1.5">
            <Label htmlFor="singbox-channel">版本渠道</Label>
            <div>
              <Segmented<'stable' | 'beta'>
                id="singbox-channel"
                value={channel}
                onChange={(next) => {
                  setChannel(next)
                  setVersion('')
                }}
                options={[
                  { value: 'stable', label: '正式版' },
                  { value: 'beta', label: '测试版' },
                ]}
              />
            </div>
          </div>
          <div className="space-y-1.5">
            <Label htmlFor="singbox-version">版本</Label>
            <Select
              disabled={loadingReleases}
              value={currentVersionValue}
              onValueChange={(next) => setVersion(next === LATEST_VERSION_SENTINEL ? '' : next)}
            >
              <SelectTrigger id="singbox-version" aria-label="版本" className="h-[34px] w-full">
                <SelectValue>{selectedVersionLabel}</SelectValue>
              </SelectTrigger>
              <SelectContent position="popper">
                {versionOptions.map((opt) => (
                  <SelectItem key={opt.value} value={opt.value}>
                    {opt.label}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          </div>
          <DialogFooter>
            <Button type="button" variant="outline" onClick={onCancel}>取消</Button>
            <Button type="button" onClick={handleConfirm}>{okText}</Button>
          </DialogFooter>
        </div>
      </DialogContent>
    </Dialog>
  )
}
