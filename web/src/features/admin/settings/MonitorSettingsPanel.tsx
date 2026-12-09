import { useCallback, useEffect, useState } from 'react'
import { ChevronDown, Pencil, Plus, Trash2 } from 'lucide-react'
import { Button, Form, Input, Modal, Popconfirm, Select, Switch, message } from '../../../components/kit'
import { MODAL_MD } from '../../../components/kit/modal'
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
  const [latencyExpanded, setLatencyExpanded] = useState(false)

  const [formOpen, setFormOpen] = useState(false)
  const [editing, setEditing] = useState<LatencyTask | null>(null)
  const [saving, setSaving] = useState(false)

  const [name, setName] = useState('')
  const [probeType, setProbeType] = useState<LatencyProbeType>('tcp')
  const [target, setTarget] = useState('')
  const [intervalSec, setIntervalSec] = useState('60')
  const [allServers, setAllServers] = useState(true)
  const [serverIDs, setServerIDs] = useState<number[]>([])
  const [enabled, setEnabled] = useState(true)

  const loadAll = useCallback(async (signal?: AbortSignal) => {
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
    } catch (err) {
      if (isCanceledRequest(err)) return
      message.error(errMsg(err))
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

  const onSubmitTask = async () => {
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
      setFormOpen(false)
      setEditing(null)
      await loadAll()
    } catch (err) {
      message.error(errMsg(err))
    } finally {
      setSaving(false)
    }
  }

  const onDeleteTask = async (id: number) => {
    try {
      await deleteLatencyTask(id)
      message.success('已删除监测任务')
      await loadAll()
    } catch (err) {
      message.error(errMsg(err))
    }
  }

  const onToggleTask = async (t: LatencyTask, checked: boolean) => {
    try {
      await updateLatencyTask(t.id, {
        name: t.name,
        type: t.type,
        target: t.target,
        interval_sec: t.interval_sec,
        all_servers: t.all_servers,
        server_ids: t.server_ids,
        enabled: checked,
      })
      await loadAll()
    } catch (err) {
      message.error(errMsg(err))
    }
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
              onChange={(checked) => void onToggleHostMonitor(checked)}
            />
          </div>
        </div>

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
                    size="small"
                    type="primary"
                    icon={<Plus size={14} />}
                    onClick={(e) => {
                      e.stopPropagation()
                      openCreate()
                    }}
                  >
                    新增任务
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
                        <Switch
                          size="small"
                          checked={t.enabled}
                          aria-label={`启用 ${t.name}`}
                          onChange={(v) => void onToggleTask(t, v)}
                        />
                        <Button
                          type="text"
                          size="small"
                          icon={<Pencil size={14} />}
                          aria-label={`编辑 ${t.name}`}
                          onClick={() => openEdit(t)}
                        />
                        <Popconfirm title={`删除监测任务「${t.name}」？`} onConfirm={() => void onDeleteTask(t.id)}>
                          <Button type="text" size="small" icon={<Trash2 size={14} />} aria-label={`删除 ${t.name}`} />
                        </Popconfirm>
                      </div>
                    </div>
                  ))}
                </div>
              )
            )}
          </>
        )}
      </div>

      <Modal
        open={formOpen}
        title={editing ? '编辑监控任务' : '新增监控任务'}
        width={MODAL_MD}
        onCancel={() => {
          setFormOpen(false)
          setEditing(null)
        }}
        footer={[
          <Button
            key="cancel"
            disabled={saving}
            onClick={() => {
              setFormOpen(false)
              setEditing(null)
            }}
          >
            取消
          </Button>,
          <Button key="save" type="primary" loading={saving} onClick={() => void onSubmitTask()}>
            保存
          </Button>,
        ]}
      >
        <Form layout="vertical">
          <Form.Item label="名称">
            <Input value={name} onChange={(e) => setName(e.target.value)} placeholder="例如：上海电信" />
          </Form.Item>
          <div className="sh-adjust-row">
            <Form.Item label="协议">
              <Select value={probeType} onChange={(v) => setProbeType(v as LatencyProbeType)} options={TYPE_OPTIONS} />
            </Form.Item>
            <Form.Item label="探测间隔（秒）">
              <Input value={intervalSec} onChange={(e) => setIntervalSec(e.target.value)} inputMode="numeric" />
            </Form.Item>
          </div>
          <Form.Item label="目标地址">
            <Input
              value={target}
              onChange={(e) => setTarget(e.target.value)}
              placeholder={probeType === 'tcp' ? '202.96.209.133:53' : probeType === 'icmp' ? '1.1.1.1' : 'https://www.cloudflare.com'}
            />
          </Form.Item>
          <Form.Item label="适用范围">
            <div className="sh-lat-scope">
              <label className="sh-lat-switch">
                <Switch size="small" checked={allServers} onChange={setAllServers} />
                <span>全部服务器</span>
              </label>
              {!allServers && (
                <Select
                  mode="multiple"
                  value={serverIDs}
                  onChange={(vals) => setServerIDs((vals as number[]).map(Number))}
                  placeholder="选择服务器"
                  options={servers.map((srv) => ({ value: srv.id, label: srv.name }))}
                />
              )}
            </div>
          </Form.Item>
        </Form>
      </Modal>
    </>
  )
}
