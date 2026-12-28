import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import type { ReactNode, UIEvent } from 'react'
import { createPortal } from 'react-dom'
import { Button } from '../../../components/ui/button'
import { Input } from '../../../components/ui/input'
import { message } from '../../../components/ui/toast'
import {
  Check,
  ChevronDown,
  Copy,
  Download,
  Search,
  ArrowUpToLine,
  X,
} from 'lucide-react'
import { errMsg, isCanceledRequest, listServers, serverLogs, setServerLogLevel, streamLogs } from '../../../lib/api'
import { showConfigApplyResult } from '../../../lib/configApply'
import { formatTimeHMS } from '../../../lib/time'
import type { Server } from '../../../lib/types'
import { parseServerId } from '../../../lib/serverNavigation'
import { useSSE } from '../../../hooks/useSSE'
import { useSearchParams } from 'react-router-dom'
import type { SSEMessage } from '../../../hooks/useSSE'
import { copyToClipboard } from '../../../lib/util'
import { VirtualList } from '../../../components/VirtualList'
import { RequestState } from '../../../components/RequestState'
import { PageHeader } from '../../../components/PageShell'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'
import '../../../styles/traffic-logs.css'
import { LogReplay, mergeLogSnapshot } from '../../../lib/logReplay'

const MAX_LIVE_LINES = 2000
const SINGBOX_LOG_LEVELS = ['trace', 'debug', 'info', 'warn', 'error', 'fatal', 'panic'] as const
type SingboxLogLevel = typeof SINGBOX_LOG_LEVELS[number]

type LogLevel = '' | 'TRACE' | 'DEBUG' | 'INFO' | 'WARN' | 'ERROR' | 'FATAL' | 'PANIC'
type LogDirection = '' | 'inbound' | 'outbound'
type DisplayMode = 'compact' | 'raw'

type ParsedLogLine = {
  raw: string
  time: string
  level: LogLevel
  direction: LogDirection
  user: string
  component: string
  context: string
  message: string
  parsed: boolean
}

type LogEntry = ParsedLogLine & { id: number }
const logEntryKey = (line: LogEntry) => line.id

function parseLogLine(raw: string): ParsedLogLine {
  let rest = raw.trimEnd()
  let time = ''
  let parsed = false

  // journalctl prefixes sing-box's own timestamp. Keep only one timestamp in
  // compact mode while preserving the complete line in raw mode and copy.
  const journalMatch = rest.match(
    /^[A-Z][a-z]{2}\s+\d{1,2}\s+(\d{2}:\d{2}:\d{2})\s+\S+\s+sing-box\[\d+\]:\s*/,
  )
  if (journalMatch) {
    time = journalMatch[1]
    rest = rest.slice(journalMatch[0].length)
    parsed = true
  }

  const timestampMatch = rest.match(
    /^(?:[+-]\d{4}\s+)?(?:\d{4}-\d{2}-\d{2}\s+)?(\d{2}:\d{2}:\d{2})\s+/,
  )
  if (timestampMatch) {
    time = timestampMatch[1]
    rest = rest.slice(timestampMatch[0].length)
    parsed = true
  }

  let level: LogLevel = ''
  const levelMatch = rest.match(/^(TRACE|DEBUG|INFO|WARN(?:ING)?|ERROR|FATAL|PANIC)\s+/i)
  if (levelMatch) {
    const value = levelMatch[1].toUpperCase()
    level = value.startsWith('WARN') ? 'WARN' : (value as LogLevel)
    rest = rest.slice(levelMatch[0].length)
    parsed = true
  }

  let context = ''
  const contextMatch = rest.match(/^\[([^\]]+)]\s*/)
  if (contextMatch) {
    context = contextMatch[1]
    rest = rest.slice(contextMatch[0].length)
  }

  let component = ''
  const componentMatch = rest.match(/^([^:\s]+):\s*/)
  if (componentMatch) {
    component = componentMatch[1]
    rest = rest.slice(componentMatch[0].length)
    parsed = true
  }

  let user = ''
  const userMatch = rest.match(/^\[([^\]]+)]\s*/)
  if (userMatch) {
    user = userMatch[1]
    rest = rest.slice(userMatch[0].length)
  }

  const directionSource = `${component} ${rest}`.toLowerCase()
  const direction: LogDirection = directionSource.includes('inbound/')
    ? 'inbound'
    : directionSource.includes('outbound/')
      ? 'outbound'
      : ''

  return {
    raw,
    time,
    level,
    direction,
    user,
    component,
    context,
    message: rest,
    parsed,
  }
}

function levelClass(level: LogLevel) {
  if (level === 'FATAL' || level === 'PANIC') return 'error'
  return level ? level.toLowerCase() : 'unknown'
}

function highlightText(value: string, keyword: string): ReactNode {
  const needle = keyword.trim()
  if (!needle) return value

  const lowerValue = value.toLocaleLowerCase()
  const lowerNeedle = needle.toLocaleLowerCase()
  const parts: ReactNode[] = []
  let cursor = 0
  let matchIndex = lowerValue.indexOf(lowerNeedle)

  while (matchIndex !== -1) {
    if (matchIndex > cursor) parts.push(value.slice(cursor, matchIndex))
    parts.push(
      <mark className="lg-highlight" key={`${matchIndex}-${parts.length}`}>
        {value.slice(matchIndex, matchIndex + needle.length)}
      </mark>,
    )
    cursor = matchIndex + needle.length
    matchIndex = lowerValue.indexOf(lowerNeedle, cursor)
  }

  if (cursor < value.length) parts.push(value.slice(cursor))
  return parts.length ? parts : value
}

function renderSemanticText(value: string, keyword: string): ReactNode {
  const tokenPattern = /(\[[^\]\r\n]+])|((?:\d{1,3}\.){3}\d{1,3}(?::\d{1,5})?)|((?:[a-zA-Z0-9](?:[a-zA-Z0-9-]*[a-zA-Z0-9])?\.)+[a-zA-Z0-9-]{2,}(?::\d{1,5})?)|(\b(?:inbound|outbound|direct|connection|connected|closed|failed|failure|error|timeout|from|to)\b)/gi
  const parts: ReactNode[] = []
  let cursor = 0
  let match = tokenPattern.exec(value)

  while (match) {
    const index = match.index
    const token = match[0]
    if (index > cursor) parts.push(highlightText(value.slice(cursor, index), keyword))

    const lowerToken = token.toLowerCase()
    const tokenClass = token.startsWith('[')
      ? 'lg-token-label'
      : lowerToken === 'failed' || lowerToken === 'failure' || lowerToken === 'error' || lowerToken === 'timeout'
        ? 'lg-token-danger'
        : lowerToken === 'inbound' || lowerToken === 'outbound' || lowerToken === 'direct'
          ? 'lg-token-route'
          : token.includes('.')
            ? 'lg-token-endpoint'
            : 'lg-token-action'

    parts.push(
      <span className={`lg-token ${tokenClass}`} key={`${index}-${parts.length}`}>
        {highlightText(token, keyword)}
      </span>,
    )
    cursor = index + token.length
    match = tokenPattern.exec(value)
  }

  if (cursor < value.length) parts.push(highlightText(value.slice(cursor), keyword))
  return parts.length ? parts : highlightText(value, keyword)
}

import { formatProtocolLabel } from '../../../lib/protocols'

/**
 * Splits "inbound/snell[Hawaii]" into the protocol and the user-defined tag.
 * The tag is empty when it merely repeats the type ("direct[direct]"), so each
 * half can own its own column without one of them sitting empty.
 */
export function compactComponent(value: string, direction: LogDirection): { proto: string; tag: string } {
  let result = value
  if (direction) {
    const prefix = `${direction}/`
    if (result.toLowerCase().startsWith(prefix)) result = result.slice(prefix.length)
  }
  const match = result.match(/^([^[]+)\[([^\]]+)]$/)
  if (!match) return { proto: result, tag: '' }
  const type = match[1].trim().toLowerCase()
  const tag = match[2].trim()
  const proto = formatProtocolLabel(type) || match[1].trim()
  if (tag.toLowerCase() === type || tag === proto) return { proto, tag: '' }
  return { proto, tag }
}

function compactMessage(value: string, direction: LogDirection) {
  if (!direction) return value
  const prefix = `${direction} `
  return value.toLowerCase().startsWith(prefix) ? value.slice(prefix.length) : value
}

function connectionId(context: string) {
  const space = context.lastIndexOf(' ')
  return space === -1 ? context : context.slice(0, space)
}

const HOST_PATTERN = /(?:\d{1,3}\.){3}\d{1,3}(?::\d{1,5})?|(?:[a-zA-Z0-9](?:[a-zA-Z0-9-]*[a-zA-Z0-9])?\.)+[a-zA-Z]{2,}(?::\d{1,5})?/

/**
 * Separates the address a log line is about from the rest of its text, so the
 * address can get its own column. Inbound rows show the connection address,
 * outbound rows the destination:
 *   "connection to example.com:443"        → example.com:443
 *   "exchanged A api.telegram.org. UDP …"  → api.telegram.org / UDP …
 */
export function splitAddress(message: string): { address: string; detail: string } {
  const connection = message.match(/^connection (?:to|from) (\S+)(.*)$/i)
  if (connection) {
    return { address: connection[1], detail: connection[2].trim() }
  }
  const host = message.match(HOST_PATTERN)
  if (host?.index !== undefined) {
    // Trailing dots belong to the sentence ("…api.telegram.org. UDP …"), not
    // to the host, so they are stripped before the remainder is rebuilt.
    const trailingDot = host[0].match(/\.+$/)
    const address = host[0].slice(0, host[0].length - (trailingDot?.[0].length ?? 0))
    const before = message.slice(0, host.index)
    const after = message.slice(host.index + address.length + (trailingDot?.[0].length ?? 0))
    const detail = `${before.trimEnd()} ${after.replace(/^[.\s]+/, '')}`
      .replace(/\s+/g, ' ')
      .trim()
    return { address, detail }
  }
  return { address: '', detail: message }
}

function formatUpdatedAt(value: number | null) {
  if (!value) return '--:--:--'
  return formatTimeHMS(value)
}

// Logs renders one node's native sing-box log stream. With serverId fixed (server
// detail tab) the node selector is hidden.
export default function Logs({
  serverId,
  serverOnline,
  serverLogLevel,
  onLogLevelChange,
  embedded = false,
  toolbar,
}: {
  serverId?: number
  serverOnline?: boolean
  serverLogLevel?: string
  onLogLevelChange?: (level: string) => void
  embedded?: boolean
  toolbar?: HTMLElement | null
} = {}) {
  const [servers, setServers] = useState<Server[]>([])
  const [params, setParams] = useSearchParams()
  const requestedId = parseServerId(params.get('server'))
  const sid = serverId ?? (servers.some((server) => server.id === requestedId) ? requestedId : null)
  const lines = 200
  const [logEntries, setLogEntries] = useState<LogEntry[]>([])
  const [loading, setLoading] = useState(false)
  const [loadError, setLoadError] = useState<string | null>(null)
  const [live, setLive] = useState(false)
  const [keyword, setKeyword] = useState('')
  const [savingLevel, setSavingLevel] = useState(false)
  const displayMode: DisplayMode = 'compact'
  const wrapLines = true
  const [following, setFollowing] = useState(true)
  const [lastUpdatedAt, setLastUpdatedAt] = useState<number | null>(null)
  const [copiedErrorId, setCopiedErrorId] = useState<number | null>(null)
  const boxRef = useRef<HTMLDivElement>(null)
  const copiedTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null)
  const followingRef = useRef(true)
  const loadAbortRef = useRef<AbortController | null>(null)
  const loadGenerationRef = useRef(0)
  const nextLogIDRef = useRef(1)
  const pendingLiveLinesRef = useRef<string[]>([])
  const liveSequenceRef = useRef(0)
  const liveEntriesRef = useRef<Array<{ sequence: number; entry: LogEntry }>>([])
  const liveFlushTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null)
  const replayRef = useRef<LogReplay | null>(null)
  const streamStartPendingRef = useRef(false)
  const streamActiveRef = useRef(false)

  const serversAbortRef = useRef<AbortController | null>(null)
  const loadServers = useCallback(async () => {
    if (serverId !== undefined) return
    serversAbortRef.current?.abort()
    const controller = new AbortController()
    serversAbortRef.current = controller
    setLoading(true)
    setLoadError(null)
    try {
      const s = await listServers(controller.signal)
      if (controller.signal.aborted) return
      setServers(s)
      setLoadError(null)
    } catch (e) {
      if (!controller.signal.aborted && !isCanceledRequest(e)) setLoadError(errMsg(e))
    } finally {
      if (serversAbortRef.current === controller) {
        serversAbortRef.current = null
        setLoading(false)
      }
    }
  }, [serverId])

  useEffect(() => {
    if (serverId !== undefined) {
      setLive(false)
      return
    }
    void loadServers()
    return () => {
      serversAbortRef.current?.abort()
    }
  }, [serverId, loadServers])

  useEffect(() => {
    if (serverId !== undefined || !servers.length || servers.some((server) => server.id === requestedId)) return
    const first = servers.find((server) => server.online) ?? servers[0]
    const next = new URLSearchParams(params)
    next.set('server', String(first.id))
    setParams(next, { replace: true })
  }, [serverId, servers, requestedId, params, setParams])

  const setFollowState = (value: boolean) => {
    followingRef.current = value
    setFollowing(value)
  }

  const scrollToLatest = useCallback((smooth = false) => {
    followingRef.current = true
    setFollowing(true)
    requestAnimationFrame(() => {
      const box = boxRef.current
      if (box) box.scrollTo({ top: 0, behavior: smooth ? 'smooth' : 'auto' })
    })
  }, [])

  const serversRef = useRef(servers)
  serversRef.current = servers
  const serverOnlineRef = useRef(serverOnline)
  serverOnlineRef.current = serverOnline

  const load = useCallback(async (quiet = false) => {
    if (!sid) return
    loadAbortRef.current?.abort()
    const controller = new AbortController()
    const generation = ++loadGenerationRef.current
    const liveSequenceAtStart = liveSequenceRef.current
    loadAbortRef.current = controller
    if (!quiet) {
      setLoading(true)
      setLoadError(null)
    }
    try {
      const t = await serverLogs(sid, lines, controller.signal)
      if (generation !== loadGenerationRef.current) return
      const entries = t
        .split('\n')
        .filter((raw) => raw.trim().length > 0)
        .map((raw) => ({ ...parseLogLine(raw), id: nextLogIDRef.current++ }))
      const arrivedDuringLoad = liveEntriesRef.current
        .filter((item) => item.sequence > liveSequenceAtStart)
        .map((item) => item.entry)
      const merged = mergeLogSnapshot(entries.map((entry) => entry.raw), arrivedDuringLoad.map((entry) => entry.raw))
        .map((raw) => ({ ...parseLogLine(raw), id: nextLogIDRef.current++ }))
      if (!streamActiveRef.current) replayRef.current = new LogReplay(entries.map((entry) => entry.raw))
      setLogEntries(merged.length > MAX_LIVE_LINES ? merged.slice(merged.length - MAX_LIVE_LINES) : merged)
      setLoadError(null)
      setLastUpdatedAt(Date.now())
      scrollToLatest()
      // Live tail is the default view; it only pauses when the stream fails
      // or the node goes offline.
      const online = serverOnlineRef.current ?? serversRef.current.find((s) => s.id === sid)?.online
      if (online !== false) setLive(true)
    } catch (e) {
      if (generation === loadGenerationRef.current && !isCanceledRequest(e)) {
        setLoadError(errMsg(e))
      }
    } finally {
      if (generation === loadGenerationRef.current) {
        loadAbortRef.current = null
        if (!quiet) setLoading(false)
      }
    }
  }, [lines, scrollToLatest, sid])

  useEffect(() => () => {
    loadGenerationRef.current += 1
    loadAbortRef.current?.abort()
    if (liveFlushTimerRef.current) clearTimeout(liveFlushTimerRef.current)
    liveFlushTimerRef.current = null
    pendingLiveLinesRef.current = []
    liveEntriesRef.current = []
    liveSequenceRef.current = 0
    replayRef.current = null
  }, [])

  // SSE live log streaming: connect to the same SSE endpoint and filter for
  // kind === "log" messages. The agent-side native log follower is started/stopped
  // via the streamLogs API call below.
  const liveUrl = sid ? `/api/admin/servers/${sid}/traffic/live` : ''
  const flushLiveLines = useCallback(() => {
    if (streamStartPendingRef.current) return
    if (liveFlushTimerRef.current) return
    // Batch bursts from the native log follower so parsing/filtering/rendering happens at
    // most ten times per second instead of once per log line.
    liveFlushTimerRef.current = setTimeout(() => {
      liveFlushTimerRef.current = null
      const pending = pendingLiveLinesRef.current.splice(0)
      if (!pending.length) return
      const fresh = replayRef.current?.consume(pending) ?? pending
      const additions = fresh.map((raw) => ({ ...parseLogLine(raw), id: nextLogIDRef.current++ }))
      if (!additions.length) return
      for (const entry of additions) {
        liveEntriesRef.current.push({ sequence: ++liveSequenceRef.current, entry })
      }
      if (liveEntriesRef.current.length > MAX_LIVE_LINES) {
        liveEntriesRef.current.splice(0, liveEntriesRef.current.length - MAX_LIVE_LINES)
      }
      // New lines are inserted above the reader; keep their place unless following.
      const box = boxRef.current
      const heightBefore = box?.scrollHeight ?? 0
      setLogEntries((current) => {
        const next = [...current, ...additions]
        return next.length > MAX_LIVE_LINES ? next.slice(next.length - MAX_LIVE_LINES) : next
      })
      setLastUpdatedAt(Date.now())
      requestAnimationFrame(() => {
        const viewer = boxRef.current
        if (!viewer) return
        if (followingRef.current) viewer.scrollTop = 0
        else viewer.scrollTop += Math.max(0, viewer.scrollHeight - heightBefore)
      })
    }, 100)
  }, [])
  const onSSEMessage = useCallback((msg: SSEMessage) => {
    if (msg.kind !== 'log' || !msg.data) return
    const logEvt = msg.data as { level: string; msg: string }
    pendingLiveLinesRef.current.push(...logEvt.msg.split('\n').filter((raw) => raw.trim().length > 0))
    flushLiveLines()
  }, [flushLiveLines])
  const { connected: sseConnected } = useSSE(liveUrl, live && !!sid, onSSEMessage)

  // Start one exact server's native log stream and always stop that same
  // server on toggle, server switch, or page unmount. If the start request
  // finishes after cleanup, send a second stop so request reordering cannot
  // leave an orphan stream running on the agent.
  useEffect(() => {
    if (!sid || !live) return
    const streamServerID = sid
    const streamLines = lines
    // Every effect lifetime owns a distinct backend reference. Reusing one ID
    // lets a delayed cleanup from an earlier StrictMode/effect generation stop
    // the newly-started stream for the same browser tab.
    const sessionID = globalThis.crypto?.randomUUID?.()
      ?? `lg-${Date.now()}-${Math.random().toString(36).slice(2)}`
    let disposed = false
    let renewTimer: ReturnType<typeof setInterval> | null = null
    streamStartPendingRef.current = true

    void streamLogs(streamServerID, { enable: true, lines: streamLines, session_id: sessionID })
      .then((response) => {
        if (disposed) {
          void streamLogs(streamServerID, { enable: false, session_id: sessionID }).catch(() => {})
          return
        }
        if (response.output === 'joined existing log stream') replayRef.current = null
        streamStartPendingRef.current = false
        streamActiveRef.current = true
        flushLiveLines()
        renewTimer = setInterval(() => {
          void streamLogs(streamServerID, { enable: true, lines: streamLines, session_id: sessionID })
            .catch((error) => {
              if (disposed) return
              message.error(`实时日志租约续期失败：${errMsg(error)}`)
              setLive(false)
            })
        }, 45_000)
      })
      .catch((e) => {
        if (disposed) return
        streamStartPendingRef.current = false
        pendingLiveLinesRef.current = []
        message.error(errMsg(e))
        setLive(false)
      })

    return () => {
      disposed = true
      streamStartPendingRef.current = false
      streamActiveRef.current = false
      if (renewTimer) clearInterval(renewTimer)
      void streamLogs(streamServerID, { enable: false, session_id: sessionID }).catch(() => {})
    }
    // The line count only takes effect when live mode is enabled. Changing it
    // is handled by the reload effect below, which first turns live mode off.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [live, sid, flushLiveLines])

  // When switching servers or line count, stop live and reload.
  useEffect(() => {
    setLive(false)
    pendingLiveLinesRef.current = []
    liveEntriesRef.current = []
    liveSequenceRef.current = 0
    replayRef.current = null
    if (liveFlushTimerRef.current) clearTimeout(liveFlushTimerRef.current)
    liveFlushTimerRef.current = null
    setLogEntries([])
    setLoadError(null)
    setLastUpdatedAt(null)
    setLoading(false)
    void load()
    return () => {
      loadGenerationRef.current += 1
      loadAbortRef.current?.abort()
    }
  }, [load])

  const filteredLines = useMemo(() => {
    const kw = keyword.trim().toLocaleLowerCase()
    if (!kw) return logEntries
    return logEntries.filter((line) => line.raw.toLocaleLowerCase().includes(kw))
  }, [keyword, logEntries])

  // Consecutive lines of one connection (inbound + outbound) share a band so
  // pairs read together; the band flips whenever the connection id changes.
  const connectionBands = useMemo(() => {
    const bands = new Map<LogEntry["id"], boolean>()
    let band = false
    let previous = ''
    for (const line of filteredLines) {
      const id = connectionId(line.context)
      if (!id || id !== previous) band = !band
      previous = id
      bands.set(line.id, band)
    }
    return bands
  }, [filteredLines])

  // Newest first: the live edge sits at the top of the viewer.
  const displayLines = useMemo(() => [...filteredLines].reverse(), [filteredLines])

  const previousSid = useRef(sid)
  useEffect(() => {
    if (previousSid.current !== sid) { previousSid.current = sid; setLive(false) }
  }, [sid])

  const current = servers.find((s) => s.id === sid)
  const isOnline = serverOnline ?? current?.online
  const activeLogLevel = (serverLogLevel ?? current?.log_level ?? 'info').toLowerCase()

  const handleServerLogLevelChange = async (nextLevel: SingboxLogLevel) => {
    if (!sid || savingLevel || nextLevel === activeLogLevel) return
    setSavingLevel(true)
    try {
      const result = await setServerLogLevel(sid, nextLevel)
      const appliedLevel = result.log_level || nextLevel
      onLogLevelChange?.(appliedLevel)
      setServers((prev) => prev.map((s) => (s.id === sid ? { ...s, log_level: appliedLevel } : s)))
      showConfigApplyResult(result)
    } catch (error) {
      message.error(errMsg(error))
    } finally {
      setSavingLevel(false)
    }
  }

  const handleScroll = (event: UIEvent<HTMLDivElement>) => {
    const box = event.currentTarget
    const isAtTop = box.scrollTop < 36
    if (isAtTop !== followingRef.current) setFollowState(isAtTop)
  }

  const handleLiveChange = (checked: boolean) => {
    if (checked && !live) replayRef.current = new LogReplay(logEntries.slice(-lines).map((entry) => entry.raw))
    setLive(checked)
    if (checked) scrollToLatest()
  }

  useEffect(() => () => {
    if (copiedTimerRef.current) clearTimeout(copiedTimerRef.current)
  }, [])

  const copyLine = async (raw: string) => {
    try {
      await copyToClipboard(raw)
      message.success('该行日志已复制')
    } catch {
      message.error('复制失败，请手动选择日志文本')
    }
  }

  const copyError = async (lineId: number, text: string) => {
    try {
      await copyToClipboard(text)
      setCopiedErrorId(lineId)
      if (copiedTimerRef.current) clearTimeout(copiedTimerRef.current)
      copiedTimerRef.current = setTimeout(() => {
        copiedTimerRef.current = null
        setCopiedErrorId((current) => (current === lineId ? null : current))
      }, 1400)
      message.success('报错信息已复制')
    } catch {
      message.error('复制失败，请手动选择报错文本')
    }
  }

  const downloadLogs = () => {
    if (!filteredLines.length) return
    const blob = new Blob([filteredLines.map((line) => line.raw).join('\n')], {
      type: 'text/plain;charset=utf-8',
    })
    const url = URL.createObjectURL(blob)
    const anchor = document.createElement('a')
    const timestamp = new Date().toISOString().replace(/[:.]/g, '-')
    anchor.href = url
    anchor.download = `sing-box-logs-${sid ?? 'server'}-${timestamp}.log`
    anchor.click()
    window.setTimeout(() => URL.revokeObjectURL(url), 1000)
  }

  const liveStatus = !live ? '已暂停' : sseConnected ? '实时' : '连接中'
  const liveTone = !live ? 'is-paused' : sseConnected ? 'is-live' : 'is-connecting'
  const emptyDescription = logEntries.length ? '没有匹配的日志' : '暂无日志'

  const toolbarControls = (
    <div className="lg-toolbar">
      {sid ? (
        <DropdownMenu>
          <DropdownMenuTrigger asChild>
            <button
              type="button"
              className="lg-level-trigger"
              disabled={savingLevel}
              aria-label="sing-box 日志级别"
            >
              <span className="lg-level-prefix">日志级别</span>
              <span className="lg-level-sep" aria-hidden="true">·</span>
              <span className="lg-level-val">{savingLevel ? '应用中…' : activeLogLevel}</span>
              <ChevronDown className="lg-level-chev" aria-hidden="true" />
            </button>
          </DropdownMenuTrigger>
          <DropdownMenuContent align="start" className="ui-dropdown-menu lg-level-menu">
            {SINGBOX_LOG_LEVELS.map((level) => {
              const selected = level === activeLogLevel
              return (
                <DropdownMenuItem
                  key={level}
                  className={`lg-level-item${selected ? ' is-selected' : ''}`}
                  onSelect={() => void handleServerLogLevelChange(level)}
                >
                  <span>{level}</span>
                  {selected ? <Check className="lg-level-check" aria-hidden="true" /> : null}
                </DropdownMenuItem>
              )
            })}
            <DropdownMenuSeparator />
            <div className="lg-level-foot">修改将重启服务</div>
          </DropdownMenuContent>
        </DropdownMenu>
      ) : null}
      <span className="ui-input-affix-wrapper lg-search">
        <span className="ui-input-prefix"><Search className="size-3.5" /></span>
        <Input
          className="ui-input h-auto border-0 bg-transparent shadow-none focus-visible:ring-0"
          placeholder="搜索"
          aria-label="搜索日志"
          value={keyword}
          onChange={(event) => setKeyword(event.target.value)}
        />
        {keyword ? (
          <button
            type="button"
            aria-label="清空"
            className="ui-input-clear"
            onClick={() => setKeyword('')}
          >
            <X size={14} />
          </button>
        ) : null}
      </span>
    </div>
  )

  return (
    <div className="lg-page">
      {!embedded && <PageHeader title="日志" />}

      {toolbar ? createPortal(toolbarControls, toolbar) : toolbarControls}

      <div className="lg-box">
        <div className="lg-statusbar">
          <div className="lg-status-group">
            <span className={`lg-live ${liveTone}`}><i />{liveStatus}</span>
            {keyword.trim() ? <span className="lg-match mono">{filteredLines.length} 条匹配</span> : null}
            {isOnline === false ? <span className="lg-offline">节点离线</span> : null}
          </div>
          <div className="lg-status-group lg-status-right">
            <span className="lg-count mono" title={`最后更新 ${formatUpdatedAt(lastUpdatedAt)}`}>
              {filteredLines.length} / {logEntries.length} 行 · {formatUpdatedAt(lastUpdatedAt)}
            </span>
            {!live && isOnline ? (
              <Button size="sm" variant="ghost" className="h-7 px-2 text-xs" onClick={() => handleLiveChange(true)}>恢复实时</Button>
            ) : null}
            <Button
              size="sm"
              variant="ghost"
              className="h-7 gap-1.5 px-2 text-xs"
              disabled={!filteredLines.length}
              onClick={downloadLogs}
              aria-label="下载日志"
            >
              <Download className="size-3.5" />
              下载
            </Button>
          </div>
        </div>

        <RequestState
          loading={loading}
          error={loadError}
          hasData={logEntries.length > 0}
          onRetry={() => {
            if (!sid && serverId === undefined) void loadServers()
            else void load()
          }}
        >
          {filteredLines.length ? (
            <div className="lg-viewer-shell">
              <VirtualList
                ref={boxRef}
                items={displayLines}
                getKey={logEntryKey}
                estimatedItemHeight={28}
                overscan={12}
                className={`lg-viewer ${wrapLines ? 'is-wrap' : 'is-nowrap'}`}
                onScroll={handleScroll}
                role="log"
                ariaLabel="sing-box 日志内容"
                header={displayMode === 'compact' ? (
                  <div className="lg-thead" aria-hidden="true">
                    <span>时间</span>
                    <span>方向</span>
                    <span>协议</span>
                    <span>标签</span>
                    <span>用户</span>
                    <span>目标</span>
                    <span>报错</span>
                    <span />
                  </div>
                ) : undefined}
                renderItem={(line) => {
                  const compact = displayMode === 'compact' && line.parsed
                  const componentText = compactComponent(line.component || 'sing-box', line.direction)
                  const compactMsg = compactMessage(line.message, line.direction)
                  const { address, detail } = splitAddress(compactMsg)
                  const tone = levelClass(line.level)
                  const isAlertTone = tone === 'warn' || tone === 'error'
                  const hasErrorContent = Boolean(detail || isAlertTone)
                  const copyableErrorText = hasErrorContent ? (compactMsg.trim() || detail) : ''
                  const errorCopied = copiedErrorId === line.id
                  return (
                    <div
                      className={`lg-line ${compact ? 'lg-line-compact' : 'lg-line-raw'} lg-line-${tone}${connectionBands.get(line.id) ? ' is-band' : ''}`}
                      title={compact ? line.raw : undefined}
                    >
                      {compact ? (
                        <>
                          <span className="lg-time">{line.time || '--:--:--'}</span>
                          <span className={`lg-dir lg-dir-${line.direction || 'none'}`}>
                            {line.direction === 'inbound' ? '入站' : line.direction === 'outbound' ? '出站' : '·'}
                          </span>
                          <span className="lg-proto" title={line.component}>
                            {componentText.proto ? highlightText(componentText.proto, keyword) : <span className="lg-cell-empty">—</span>}
                          </span>
                          <span className="lg-tag" title={line.component}>
                            {componentText.tag ? highlightText(componentText.tag, keyword) : <span className="lg-cell-empty">—</span>}
                          </span>
                          <span className="lg-user" title={line.user ? `用户 ${line.user}` : undefined}>
                            {line.user ? highlightText(line.user, keyword) : <span className="lg-cell-empty">—</span>}
                          </span>
                          <span className="lg-address" title={address || undefined}>
                            {address ? highlightText(address, keyword) : <span className="lg-cell-empty">—</span>}
                          </span>
                          <div className={`lg-error-cell${hasErrorContent ? '' : ' is-empty'}`}>
                            <div
                              className={`lg-error-scroll${tone === 'warn' || tone === 'error' ? ` is-${tone}` : ''}`}
                              title={detail || undefined}
                              tabIndex={hasErrorContent ? 0 : undefined}
                            >
                              <span className="lg-error-content">
                                {isAlertTone ? (
                                  <>
                                    <span className={`lg-badge lg-badge-${tone}`}>{line.level}</span>
                                    {detail ? <span className="lg-error-text">{renderSemanticText(detail, keyword)}</span> : null}
                                  </>
                                ) : detail ? (
                                  <span className="lg-error-text">{renderSemanticText(detail, keyword)}</span>
                                ) : (
                                  <span className="lg-cell-empty">—</span>
                                )}
                              </span>
                            </div>
                            {copyableErrorText ? (
                              <button
                                type="button"
                                className={`lg-error-copy${errorCopied ? ' is-copied' : ''}`}
                                onClick={() => void copyError(line.id, copyableErrorText)}
                                title="复制报错信息"
                                aria-label="复制报错信息"
                              >
                                {errorCopied ? <Check aria-hidden="true" /> : <Copy aria-hidden="true" />}
                                <span>{errorCopied ? '已复制' : '复制报错'}</span>
                              </button>
                            ) : null}
                          </div>
                        </>
                      ) : (
                        <span className="lg-raw-text">{renderSemanticText(line.raw, keyword)}</span>
                      )}
                      <button
                        type="button"
                        className="lg-copy-button"
                        onClick={() => copyLine(line.raw)}
                        title="复制该行"
                        aria-label="复制该行日志"
                      >
                        <Copy />
                      </button>
                    </div>
                  )
                }}
              />

              {!following ? (
                <Button
                  className="lg-jump-latest h-7 gap-1.5 px-2.5 text-xs"
                  size="sm"
                  onClick={() => scrollToLatest(true)}
                >
                  <ArrowUpToLine className="size-3.5" />
                  回到最新
                </Button>
              ) : null}
            </div>
          ) : (
            <div className="lg-empty">{emptyDescription}</div>
          )}
        </RequestState>
      </div>
    </div>
  )
}
