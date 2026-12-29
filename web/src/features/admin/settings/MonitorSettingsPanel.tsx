import { useCallback, useEffect, useState } from 'react'
import { ChevronDown, Pencil, Plus, Trash2 } from 'lucide-react'
import { Alert } from '../../../components/ui/alert'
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
import { Checkbox } from '../../../components/ui/checkbox'
import {
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '../../../components/ui/dialog'
import { Input } from '../../../components/ui/input'
import { Label } from '../../../components/ui/label'
import { SimpleSelect } from '../../../components/ui/simple-select'
import { Switch } from '../../../components/ui/switch'
import { message } from '../../../components/ui/toast'
import {
  createLatencyTask,
  deleteLatencyTask,
  errMsg,
  getMonitorSettings,
  isCanceledRequest,
  listLatencyTasks,
  listServers,
  updateLatencyTask,
  updateMonitorSettings,
} from '../../../lib/api'
import { setCachedHostMonitorEnabled } from '../../../lib/monitorSettings'
import type { LatencyProbeType, LatencyTask, Server } from '../../../lib/types'
import '../../../styles/server-host.css'

const TYPE_OPTIONS: { value: LatencyProbeType; label: string }[] = [
  { value: 'tcp', label: 'TCP' },
  { value: 'icmp', label: 'ICMP' },
  { value: 'http', label: 'HTTP' },
]

export default function MonitorSettingsPanel() {
  const [hostEnabled, setHostEnabled] = useState(true)
  const [togglingHost, setTogglingHost] = useState(false)
  const [tasks, setTasks] = useState<LatencyTask[]>([])
  const [servers, setServers] = useState<Server[]>([])
  const [loading, setLoading] = useState(true)
  const [loadError, setLoadError] = useState<string | null>(null)
  const [latencyExpanded, setLatencyExpanded] = useState(false)

  const [formOpen, setFormOpen] = useState(false)
  const [editing, setEditing] = useState<LatencyTask | null>(null)
  const [saving, setSaving] = useState(false)
  const [deletingTask, setDeletingTask] = useState<LatencyTask | null>(null)
  const [deletingBusy, setDeletingBusy] = useState(false)

  const [name, setName] = useState('')
  const [probeType, setProbeType] = useState<LatencyProbeType>('tcp')
  const [target, setTarget] = useState('')
  const [intervalSec, setIntervalSec] = useState('60')
  const [allServers, setAllServers] = useState(true)
  const [serverIDs, setServerIDs] = useState<number[]>([])
  const [enabled, setEnabled] = useState(true)

  const loadAll = useCallback(async (signal?: AbortSignal) => {
    setLoadError(null)
    try {
      const [cfg, taskList, serverList] = await Promise.all([
        getMonitorSettings(signal),
        listLatencyTasks(signal),
        listServers(signal),
      ])
      if (signal?.aborted) return
      const nextEnabled = cfg?.host_monitor_enabled !== false
      setHostEnabled(nextEnabled)
      setCachedHostMonitorEnabled(nextEnabled)
      setTasks(taskList)
      setServers(serverList)
      setLoadError(null)
    } catch (err) {
      if (isCanceledRequest(err)) return
      const msg = errMsg(err)
      setLoadError(msg)
      message.error(msg)
    } finally {
      if (!signal?.aborted) setLoading(false)
    }
  }, [])

  useEffect(() => {
    const controller = new AbortController()
    void loadAll(controller.signal)
    return () => controller.abort()
  }, [loadAll])

  const onToggleHostMonitor = async (checked: boolean) => {
    setTogglingHost(true)
    try {
      const res = await updateMonitorSettings(checked)
      const next = res.host_monitor_enabled !== false
      setHostEnabled(next)
      setCachedHostMonitorEnabled(next)
      message.success(next ? '已开启主机监控' : '已关闭主机监控')
    } catch (err) {
      message.error(errMsg(err))
    } finally {
      setTogglingHost(false)
    }
  }

  const openCreate = () => {
    setEditing(null)
    setName('')
    setProbeType('tcp')
    setTarget('')
    setIntervalSec('60')
    setAllServers(true)
    setServerIDs([])
    setEnabled(true)
    setFormOpen(true)
  }

  const openEdit = (t: LatencyTask) => {
    setEditing(t)
    setName(t.name)
    setProbeType(t.type)
    setTarget(t.target)
    setIntervalSec(String(t.interval_sec || 60))
    setAllServers(t.all_servers)
    setServerIDs(t.server_ids || [])
    setEnabled(t.enabled)
    setFormOpen(true)
  }

  const closeForm = () => {
    setFormOpen(false)
    setEditing(null)
  }

  const onSubmitTask = async (e?: React.FormEvent) => {
    e?.preventDefault()
    const trimmedName = name.trim()
    const trimmedTarget = target.trim()
    const interval = Number(intervalSec)
    if (!trimmedName) {
      message.error('请输入任务名称')
      return
    }
    if (!trimmedTarget) {
      message.error('请输入监测目标')
      return
    }
    if (!Number.isFinite(interval) || interval < 10 || interval > 3600) {
      message.error('探测间隔需在 10 到 3600 秒之间')
      return
    }
    setSaving(true)
    try {
      const payload = {
        name: trimmedName,
        type: probeType,
        target: trimmedTarget,
        interval_sec: Math.round(interval),
        all_servers: allServers,
        server_ids: allServers ? [] : serverIDs,
        enabled,
      }
      if (editing) {
        await updateLatencyTask(editing.id, payload)
        message.success('监测任务已更新')
      } else {
        await createLatencyTask(payload)
        message.success('监测任务已创建')
      }
      closeForm()
      await loadAll()
    } catch (err) {
      message.error(errMsg(err))
    } finally {
      setSaving(false)
    }
  }

  const confirmDeleteTask = async () => {
    if (!deletingTask) return
    setDeletingBusy(true)
    try {
      await deleteLatencyTask(deletingTask.id)
      message.success('已删除监测任务')
      setDeletingTask(null)
      await loadAll()
    } catch (err) {
      message.error(errMsg(err))
    } finally {
      setDeletingBusy(false)
    }
  }

  const toggleServerID = (id: number, checked: boolean) => {
    setServerIDs((prev) => (checked ? (prev.includes(id) ? prev : [...prev, id]) : prev.filter((item) => item !== id)))
  }

  return (
    <>
      <div className="ui-card settings-card settings-rows">
        <div className="settings-row">
          <div className="settings-row-main">
            <b>主机监控</b>
          </div>
          <div className="settings-actions">
            <Switch
              checked={hostEnabled}
              disabled={loading || togglingHost}
              aria-label="主机监控开关"
              onCheckedChange={(checked) => void onToggleHostMonitor(checked)}
            />
          </div>
        </div>

        {loadError && (
          <div className="settings-row">
            <Alert
              className="settings-notify-alert"
              variant="destructive"
              showIcon
              action={
                <Button type="button" size="sm" variant="ghost" onClick={() => void loadAll()}>
                  重试
                </Button>
              }
            >
              {loadError}
            </Alert>
          </div>
        )}

        {hostEnabled && (
          <>
            <div
              className="settings-row settings-row-toggle"
              role="button"
              tabIndex={0}
              aria-expanded={latencyExpanded}
              onClick={() => setLatencyExpanded((prev) => !prev)}
              onKeyDown={(e) => {
                if (e.key === 'Enter' || e.key === ' ') {
                  e.preventDefault()
                  setLatencyExpanded((prev) => !prev)
                }
              }}
            >
              <div className="settings-row-main">
                <b>延迟监测</b>
              </div>
              <div className="settings-actions">
                {latencyExpanded && (
                  <Button
                    type="button"
                    variant="ghost"
                    size="icon-sm"
                    className="size-7 text-[var(--console-muted)] hover:text-[var(--console-ink)]"
                    aria-label="新增监测任务"
                    onClick={(e) => {
                      e.stopPropagation()
                      openCreate()
                    }}
                  >
                    <Plus className="size-4" />
                  </Button>
                )}
                <ChevronDown
                  size={16}
                  className={`settings-row-chev${latencyExpanded ? ' is-open' : ''}`}
                  aria-hidden="true"
                />
              </div>
            </div>
            {latencyExpanded && (
              loading ? (
                <div className="settings-row">
                  <span className="settings-note">加载中…</span>
                </div>
              ) : tasks.length === 0 ? (
                <div className="settings-row">
                  <span className="settings-note">暂无全局监测任务</span>
                </div>
              ) : (
                <div className="settings-files">
                  {tasks.map((t) => (
                    <div className="settings-file" key={t.id}>
                      <div className="settings-file-main">
                        <div className="sh-lat-task-title">
                          <strong className="settings-file-name">{t.name}</strong>
                          <span className="ui-tag">{t.type.toUpperCase()}</span>
                          <span className="settings-row-meta">
                            {t.all_servers ? '全部服务器' : `${t.server_ids?.length || 0} 台服务器`} · {t.interval_sec}s
                          </span>
                        </div>
                        <div className="sh-lat-task-target">{t.target}</div>
                      </div>
                      <div className="sh-lat-task-ops">
                        <Button
                          type="button"
                          variant="ghost"
                          size="icon-sm"
                          className="size-7 text-[var(--console-muted)] hover:text-[var(--console-ink)]"
                          aria-label={`编辑 ${t.name}`}
                          onClick={() => openEdit(t)}
                        >
                          <Pencil className="size-3.5" />
                        </Button>
                        <Button
                          type="button"
                          variant="ghost"
                          size="icon-sm"
                          className="size-7 text-[var(--console-muted)] hover:text-[var(--console-error)]"
                          aria-label={`删除 ${t.name}`}
                          onClick={() => setDeletingTask(t)}
                        >
                          <Trash2 className="size-3.5" />
                        </Button>
                      </div>
                    </div>
                  ))}
                </div>
              )
            )}
          </>
        )}
      </div>

      <Dialog open={formOpen} onOpenChange={(open) => { if (!open && !saving) closeForm() }}>
        <DialogContent className="gap-5 rounded-[var(--app-radius)] border-[var(--console-border)] bg-[var(--console-container)] p-6 sm:max-w-[520px]">
          <DialogHeader>
            <DialogTitle className="text-[15px] font-semibold">
              {editing ? '编辑监控任务' : '新增监控任务'}
            </DialogTitle>
          </DialogHeader>
          <form onSubmit={(e) => void onSubmitTask(e)} className="flex flex-col gap-4">
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="lat-task-name" className="text-[13px] font-medium text-[var(--console-muted)]">
                名称
              </Label>
              <Input
                id="lat-task-name"
                className="h-[34px]"
                value={name}
                onChange={(e) => setName(e.target.value)}
                placeholder="例如：上海电信"
              />
            </div>

            <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
              <div className="flex flex-col gap-1.5">
                <Label className="text-[13px] font-medium text-[var(--console-muted)]">协议</Label>
                <SimpleSelect
                  aria-label="协议"
                  value={probeType}
                  onValueChange={(v) => setProbeType(v as LatencyProbeType)}
                  options={TYPE_OPTIONS}
                />
              </div>
              <div className="flex flex-col gap-1.5">
                <Label htmlFor="lat-task-interval" className="text-[13px] font-medium text-[var(--console-muted)]">
                  探测间隔（秒）
                </Label>
                <Input
                  id="lat-task-interval"
                  className="h-[34px]"
                  value={intervalSec}
                  onChange={(e) => setIntervalSec(e.target.value)}
                  inputMode="numeric"
                />
              </div>
            </div>

            <div className="flex flex-col gap-1.5">
              <Label htmlFor="lat-task-target" className="text-[13px] font-medium text-[var(--console-muted)]">
                目标地址
              </Label>
              <Input
                id="lat-task-target"
                className="h-[34px]"
                value={target}
                onChange={(e) => setTarget(e.target.value)}
                placeholder={probeType === 'tcp' ? '202.96.209.133:53' : probeType === 'icmp' ? '1.1.1.1' : 'https://www.cloudflare.com'}
              />
            </div>

            <div className="flex flex-col gap-2">
              <Label className="text-[13px] font-medium text-[var(--console-muted)]">适用范围</Label>
              <div className="sh-lat-scope">
                <label className="sh-lat-switch">
                  <Switch size="sm" checked={allServers} onCheckedChange={setAllServers} />
                  <span>全部服务器</span>
                </label>
                {!allServers && (
                  <div className="flex max-h-40 flex-col gap-1.5 overflow-y-auto overscroll-contain rounded-[var(--app-radius-pop)] border border-[var(--console-border)] bg-[var(--console-surface)] p-2">
                    {servers.length === 0 ? (
                      <span className="px-1 py-2 text-center text-xs text-[var(--console-faint)]">暂无服务器</span>
                    ) : (
                      servers.map((srv) => {
                        const checked = serverIDs.includes(srv.id)
                        return (
                          <label
                            key={srv.id}
                            className="flex cursor-pointer items-center gap-2 rounded px-1.5 py-1 text-[13px] text-[var(--console-ink)] hover:bg-[var(--console-hover)]"
                          >
                            <Checkbox
                              checked={checked}
                              onCheckedChange={(v) => toggleServerID(srv.id, v === true)}
                            />
                            <span className="truncate">{srv.name}</span>
                          </label>
                        )
                      })
                    )}
                  </div>
                )}
              </div>
            </div>

            <DialogFooter className="mt-1 gap-2">
              <Button
                type="button"
                variant="outline"
                className="h-[34px] px-3.5 text-[13px]"
                disabled={saving}
                onClick={closeForm}
              >
                取消
              </Button>
              <Button type="submit" className="h-[34px] px-3.5 text-[13px]" loading={saving}>
                保存
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

      <AlertDialog open={!!deletingTask} onOpenChange={(open) => { if (!open && !deletingBusy) setDeletingTask(null) }}>
        <AlertDialogContent className="rounded-[var(--app-radius)] border-[var(--console-border)] bg-[var(--console-container)] sm:max-w-[420px]">
          <AlertDialogHeader>
            <AlertDialogTitle className="text-[15px] font-semibold">
              {deletingTask ? `删除监测任务「${deletingTask.name}」？` : ''}
            </AlertDialogTitle>
            <AlertDialogDescription>
              删除后将停止该延迟监测任务。
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel className="h-[34px] px-3.5 text-[13px]" disabled={deletingBusy}>
              取消
            </AlertDialogCancel>
            <AlertDialogAction
              variant="destructive"
              className="h-[34px] px-3.5 text-[13px]"
              disabled={deletingBusy}
              onClick={(e) => {
                e.preventDefault()
                void confirmDeleteTask()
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
