import { useCallback, useEffect, useRef, useState } from 'react'
import { Link } from 'react-router-dom'
import { AlertCircle, RefreshCw, Search, Trash2 } from 'lucide-react'
import { Button, Input, Popconfirm, Select, message } from '../../../components/kit'
import { RequestState } from '../../../components/RequestState'
import { clearPanelEvents, errMsg, isCanceledRequest, listPanelEvents } from '../../../lib/api'
import type { PanelEvent } from '../../../lib/api'

const CATEGORY_OPTIONS = [
  { value: 'all', label: '全部分类' },
  { value: 'config', label: '配置' },
  { value: 'agent', label: '节点' },
  { value: 'subscription', label: '订阅' },
  { value: 'user', label: '用户' },
  { value: 'backup', label: '备份' },
]

function formatEventTime(iso: string): string {
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return iso
  const pad = (n: number) => String(n).padStart(2, '0')
  return `${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`
}

export default function PanelLogsPanel() {
  const [category, setCategory] = useState('all')
  const [onlyAbnormal, setOnlyAbnormal] = useState(false)
  const [query, setQuery] = useState('')
  const [debouncedQuery, setDebouncedQuery] = useState('')
  const [events, setEvents] = useState<PanelEvent[]>([])
  const [hasMore, setHasMore] = useState(false)
  const [loading, setLoading] = useState(true)
  const [loadingMore, setLoadingMore] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const reqRef = useRef<{ gen: number; controller: AbortController | null }>({ gen: 0, controller: null })

  useEffect(() => {
    const timer = setTimeout(() => setDebouncedQuery(query.trim()), 200)
    return () => clearTimeout(timer)
  }, [query])

  const buildParams = useCallback((offset = 0) => {
    const params: { level?: string; category?: string; q?: string; offset?: number; limit?: number } = { limit: 50 }
    if (onlyAbnormal) params.level = 'abnormal'
    if (category !== 'all') params.category = category
    if (debouncedQuery) params.q = debouncedQuery
    if (offset > 0) params.offset = offset
    return params
  }, [category, onlyAbnormal, debouncedQuery])

  const load = useCallback(() => {
    reqRef.current.controller?.abort()
    const controller = new AbortController()
    const gen = ++reqRef.current.gen
    reqRef.current.controller = controller
    setLoadingMore(false)
    setLoading(true)
    setError(null)
    listPanelEvents(buildParams(0), controller.signal)
      .then((res) => {
        if (gen !== reqRef.current.gen) return
        setEvents(res.events)
        setHasMore(res.has_more)
      })
      .catch((e) => {
        if (gen === reqRef.current.gen && !isCanceledRequest(e)) setError(errMsg(e))
      })
      .finally(() => {
        if (gen === reqRef.current.gen) {
          reqRef.current.controller = null
          setLoading(false)
        }
      })
  }, [buildParams])

  useEffect(() => {
    load()
    return () => {
      reqRef.current.gen++
      reqRef.current.controller?.abort()
    }
  }, [load])

  const loadMore = async () => {
    if (loadingMore || loading || reqRef.current.controller) return
    const controller = new AbortController()
    const gen = ++reqRef.current.gen
    reqRef.current.controller = controller
    setLoadingMore(true)
    try {
      const res = await listPanelEvents(buildParams(events.length), controller.signal)
      if (gen !== reqRef.current.gen) return
      setEvents((prev) => [...prev, ...res.events])
      setHasMore(res.has_more)
    } catch (e) {
      if (gen === reqRef.current.gen && !isCanceledRequest(e)) message.error(errMsg(e))
    } finally {
      if (gen === reqRef.current.gen) {
        reqRef.current.controller = null
        setLoadingMore(false)
      }
    }
  }

  const doClear = async () => {
    try {
      await clearPanelEvents()
      reqRef.current.gen++
      reqRef.current.controller?.abort()
      reqRef.current.controller = null
      setLoading(false)
      setLoadingMore(false)
      setError(null)
      setEvents([])
      setHasMore(false)
      message.success('已清空日志')
    } catch (e) {
      message.error(errMsg(e))
    }
  }

  const renderTarget = (ev: PanelEvent) => {
    if (!ev.target) return null
    if (ev.server_id) {
      return <Link className="panel-log-target entity-link" to={`/admin/servers/${ev.server_id}`}>{ev.target}</Link>
    }
    if (ev.user_id) {
      return <Link className="panel-log-target entity-link" to={`/admin/users/${ev.user_id}`}>{ev.target}</Link>
    }
    return <span className="panel-log-target">{ev.target}</span>
  }

  return (
    <div className="ui-card settings-card panel-logs-card">
      <div className="panel-logs-bar">
        <div className="panel-logs-bar-filters">
          <Select
            size="small"
            className="panel-logs-select"
            value={category}
            options={CATEGORY_OPTIONS}
            onChange={(val) => setCategory(String(val))}
            aria-label="日志分类"
          />
          <button
            type="button"
            className={`panel-logs-toggle${onlyAbnormal ? ' is-active' : ''}`}
            aria-pressed={onlyAbnormal}
            onClick={() => setOnlyAbnormal((v) => !v)}
          >
            <AlertCircle size={13} />
            仅异常
          </button>
        </div>
        <div className="panel-logs-bar-search">
          <Input
            size="small"
            className="panel-logs-search"
            prefix={<Search size={13} />}
            placeholder="搜索操作、对象或报错"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            allowClear
          />
        </div>
        <div className="panel-logs-bar-actions">
          <Button size="small" type="text" icon={<RefreshCw size={14} />} loading={loading} aria-label="刷新日志" onClick={load} />
          <Popconfirm title="清空全部面板日志？" okText="清空" cancelText="取消" onConfirm={doClear}>
            <Button size="small" type="text" icon={<Trash2 size={14} />} disabled={events.length === 0} aria-label="清空日志" />
          </Popconfirm>
        </div>
      </div>

      <div className="panel-logs-body">
        <RequestState
          loading={loading && events.length === 0}
          error={error}
          hasData={events.length > 0}
          empty={!loading && !error && events.length === 0}
          emptyDescription="暂无日志"
          onRetry={load}
        >
          <div className="panel-logs-list">
            {events.map((ev) => (
              <div key={ev.id} className={`panel-log-row is-${ev.level}`}>
                <div className="panel-log-line">
                  <div className="panel-log-main">
                    <span className={`panel-log-dot is-${ev.level}`} aria-hidden="true" />
                    <span className="panel-log-action">{ev.action}</span>
                    {ev.target && (
                      <>
                        <span className="panel-log-sep" aria-hidden="true">·</span>
                        {renderTarget(ev)}
                      </>
                    )}
                    {ev.message && !ev.error && (
                      <span className="panel-log-inline-msg">{ev.message}</span>
                    )}
                  </div>
                  <div className="panel-log-meta">
                    {ev.actor && <span className="panel-log-actor">{ev.actor}</span>}
                    <time className="mono panel-log-time" dateTime={ev.created_at}>{formatEventTime(ev.created_at)}</time>
                  </div>
                </div>
                {ev.error && (
                  <div className="mono panel-log-err">{ev.error}</div>
                )}
              </div>
            ))}
          </div>
        </RequestState>
      </div>
      {hasMore && (
        <div className="panel-logs-foot">
          <Button size="small" type="text" loading={loadingMore} onClick={loadMore}>加载更多</Button>
        </div>
      )}
    </div>
  )
}
