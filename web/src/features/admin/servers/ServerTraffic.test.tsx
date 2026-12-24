import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { getServerTraffic } from '../../../lib/api'
import { useSSE, type SSEMessage } from '../../../hooks/useSSE'
import ServerTraffic, { TrafficTrend } from './ServerTraffic'
import { formatTimeHMS } from '../../../lib/time'

vi.mock('../../../lib/api', () => ({
  getServerTraffic: vi.fn(),
  errMsg: (error: Error) => error.message,
  isCanceledRequest: () => false,
}))
vi.mock('../../../hooks/useSSE', () => ({ useSSE: vi.fn() }))

const SERVER_TS = Date.UTC(2026, 9, 25, 10, 0, 0)
const rates = { upload_rate: 512, download_rate: 1024 }
let monotonicMs = 0
let onTraffic: (message: SSEMessage) => void

beforeEach(() => {
  vi.useFakeTimers({ toFake: ['Date', 'setTimeout', 'clearTimeout', 'setInterval', 'clearInterval'] })
  vi.setSystemTime(SERVER_TS)
  monotonicMs = 1000
  vi.spyOn(performance, 'now').mockImplementation(() => monotonicMs)
  vi.stubGlobal('ResizeObserver', class {
    observe() {}
    unobserve() {}
    disconnect() {}
  })
  vi.mocked(getServerTraffic).mockImplementation(() => new Promise(() => {}))
  vi.mocked(useSSE).mockImplementation((_url, _enabled, onMessage) => {
    onTraffic = onMessage
    return { connected: true }
  })
})

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
  vi.useRealTimers()
})

function emit(message: Partial<SSEMessage> = {}) {
  act(() => onTraffic({ kind: 'traffic', ts: SERVER_TS, age_ms: 0, data: rates, ...message }))
}

function advance(milliseconds: number) {
  act(() => {
    monotonicMs += milliseconds
    vi.advanceTimersByTime(milliseconds)
  })
}

function expectRates(active: boolean) {
  const card = screen.getByText('实时速率').parentElement!
  expect(within(card).getByText(active ? '↓ 1.00 KB/s' : '↓ 0 B/s')).toBeTruthy()
  expect(within(card).getByText(active ? '↑ 512 B/s' : '↑ 0 B/s')).toBeTruthy()
}

describe('live traffic freshness', () => {
  it.each([-120_000, 120_000])('expires samples after 15 seconds with browser clock offset %d ms', (offset) => {
    vi.setSystemTime(SERVER_TS + offset)
    render(<ServerTraffic serverId={1} />)
    emit()
    expectRates(true)

    advance(12_000)
    expectRates(true)
    advance(3000)
    expectRates(false)

    const chart = screen.getByRole('img', { name: '上传下载实时速度趋势图' })
    expect(within(chart).getByText(formatTimeHMS(SERVER_TS))).toBeTruthy()
    expect(within(chart).getByText(formatTimeHMS(SERVER_TS + 15_000))).toBeTruthy()
  })

  it('ignores forward and backward changes to the browser wall clock', () => {
    render(<ServerTraffic serverId={1} />)
    emit()
    vi.setSystemTime(SERVER_TS + 12 * 60 * 60 * 1000)
    advance(6000)
    expectRates(true)

    vi.setSystemTime(SERVER_TS - 12 * 60 * 60 * 1000)
    advance(6000)
    expectRates(true)
    advance(3000)
    expectRates(false)
  })

  it('expires stale backlog immediately without refreshing its baseline with synthetic zero points', () => {
    vi.setSystemTime(SERVER_TS - 120_000)
    render(<ServerTraffic serverId={1} />)
    emit({ age_ms: 60_000 })
    expectRates(false)
    const chart = screen.getByRole('img', { name: '上传下载实时速度趋势图' })
    expect(within(chart).getByText(formatTimeHMS(SERVER_TS + 60_000))).toBeTruthy()
    const zeroLine = chart.querySelector('.tr-line-download')!.getAttribute('points')

    advance(3000)
    expectRates(false)
    expect(chart.querySelector('.tr-line-download')!.getAttribute('points')).toBe(zeroLine)

    emit({ ts: SERVER_TS + 63_000 })
    expectRates(true)
    advance(15_000)
    expectRates(false)
  })

  it.each([undefined, Number.NaN, -1])('starts freshness on receipt when server age is %s', (age) => {
    vi.setSystemTime(SERVER_TS + 120_000)
    render(<ServerTraffic serverId={1} />)
    emit({ age_ms: age })
    expectRates(true)
    advance(15_000)
    expectRates(false)
  })

  it('clears an unavailable sample immediately and accepts the next live sample', () => {
    render(<ServerTraffic serverId={1} />)
    emit()
    expectRates(true)
    emit({ data: null })
    expectRates(false)
    advance(3000)
    emit({ ts: SERVER_TS + 3000 })
    expectRates(true)
  })

  it('retains traffic history load error with retry action instead of showing empty state', async () => {
    vi.useRealTimers()
    vi.mocked(getServerTraffic)
      .mockRejectedValueOnce(new Error('metrics backend timeout'))
      .mockResolvedValueOnce({
        available: true,
        updated_at: '2026-10-25T10:00:00Z',
        step_seconds: 3600,
        upload: 100,
        download: 200,
        unattributed_upload: 0,
        unattributed_download: 0,
        points: [{ time: '2026-10-25T10:00:00Z', upload: 100, download: 200 }],
        ports: [],
      } as never)

    render(<ServerTraffic serverId={1} />)

    expect(await screen.findByText('加载失败')).toBeTruthy()
    expect(screen.getByText('metrics backend timeout')).toBeTruthy()
    expect(screen.queryByText('暂无数据')).toBeNull()

    fireEvent.click(screen.getByRole('button', { name: '重试' }))
    await waitFor(() => expect(getServerTraffic).toHaveBeenCalledTimes(2))
    await waitFor(() => expect(screen.queryByText('加载失败')).toBeNull())
    expect(screen.getAllByText('300 B').length).toBeGreaterThan(0)
  })

  it('formats daily traffic buckets in the server-provided timezone instead of UTC', () => {
    render(
      <TrafficTrend
        points={[
          { time: '2026-12-22T16:00:00Z', upload: 100, download: 200, upload_rate: 0, download_rate: 0, tcp_connections: 0, udp_connections: 0 },
          { time: '2026-12-23T16:00:00Z', upload: 300, download: 400, upload_rate: 0, download_rate: 0, tcp_connections: 0, udp_connections: 0 },
        ]}
        range="30d"
        stepSeconds={86400}
        mode="usage"
        timezone="Asia/Shanghai"
      />,
    )
    const chart = screen.getByRole('img', { name: '上传下载历史流量柱状图' })
    expect(within(chart).getByText('12/23')).toBeTruthy()
    expect(within(chart).getByText('12/24')).toBeTruthy()
  })
})
