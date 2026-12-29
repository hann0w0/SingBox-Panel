import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { getServerTraffic } from '../../../lib/api'
import { useSSE, type SSEMessage } from '../../../hooks/useSSE'
import ServerTraffic, { TrafficTrend } from './ServerTraffic'
import { clientXToViewBoxX } from './svgChart'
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

  it('syncs viewBox height to rendered SVG height and aligns hovered bar with cursor', () => {
    const rectSpy = vi.spyOn(Element.prototype, 'getBoundingClientRect').mockReturnValue({
      x: 100,
      y: 0,
      left: 100,
      top: 0,
      right: 700,
      bottom: 208,
      width: 600,
      height: 208,
      toJSON: () => ({}),
    } as DOMRect)

    const points = Array.from({ length: 10 }, (_, idx) => ({
      time: `2026-12-${String(idx + 1).padStart(2, '0')}T00:00:00Z`,
      upload: (idx + 1) * 1024,
      download: (idx + 1) * 2048,
      upload_rate: 0,
      download_rate: 0,
      tcp_connections: 0,
      udp_connections: 0,
    }))

    render(
      <TrafficTrend
        points={points}
        range="30d"
        stepSeconds={86400}
        mode="usage"
        timezone="Asia/Shanghai"
      />,
    )

    const chart = screen.getByRole('img', { name: '上传下载历史流量柱状图' })
    expect(chart.getAttribute('viewBox')).toBe('0 0 600 208')

    // Plot area for width=600: left=56, right=26, chartWidth=518, slotWidth=51.8.
    // Bar 1 center is at viewBox x = 56 + 51.8 * 1.5 = 133.7 => clientX = 100 + 133.7.
    fireEvent.mouseMove(chart, { clientX: 233.7 })
    expect(within(chart).getByText('下载：4.00 KB')).toBeTruthy()
    expect(within(chart).getByText('上传：2.00 KB')).toBeTruthy()

    // Bar 8 center is at viewBox x = 56 + 51.8 * 8.5 = 496.3 => clientX = 100 + 496.3.
    fireEvent.mouseMove(chart, { clientX: 596.3 })
    expect(within(chart).getByText('下载：18.00 KB')).toBeTruthy()
    expect(within(chart).getByText('上传：9.00 KB')).toBeTruthy()

    rectSpy.mockRestore()
  })

  it('maps pointer clientX accurately when SVG viewBox is letterboxed by height', () => {
    // 600x250 viewBox rendered inside a 600x200 box => scale=0.8, renderedWidth=480, offsetX=60.
    const rect = { left: 100, width: 600, height: 200 }
    expect(clientXToViewBoxX(160, rect, 600, 250)).toBeCloseTo(0, 5)
    expect(clientXToViewBoxX(400, rect, 600, 250)).toBeCloseTo(300, 5)
    expect(clientXToViewBoxX(640, rect, 600, 250)).toBeCloseTo(600, 5)
  })

  it('expands multi-user inbounds into per-user usage rows in the traffic table', async () => {
    vi.useRealTimers()
    vi.mocked(getServerTraffic).mockResolvedValue({
      available: true,
      range: '24h',
      step_seconds: 3600,
      timezone: 'Asia/Shanghai',
      traffic_reset_day: 1,
      updated_at: '2026-12-29T09:00:00Z',
      upload: 3072,
      download: 6144,
      upload_rate: 0,
      download_rate: 0,
      tcp_connections: 0,
      udp_connections: 0,
      unattributed_upload: 0,
      unattributed_download: 0,
      points: [],
      ports: [
        {
          inbound_id: 10,
          tag: 'vless-in',
          port: 443,
          type: 'vless',
          upload: 3072,
          download: 6144,
          points: [],
          users: [
            { user_id: 1, email: 'alice', upload: 1024, download: 2048 },
            { user_id: 2, email: 'bob', upload: 2048, download: 4096 },
          ],
        },
        {
          inbound_id: 11,
          tag: 'ss-single',
          port: 8388,
          type: 'shadowsocks',
          upload: 512,
          download: 1024,
          points: [],
        },
      ],
    })

    render(
      <MemoryRouter>
        <ServerTraffic serverId={1} />
      </MemoryRouter>,
    )

    await waitFor(() => {
      expect(screen.getByText('alice')).toBeTruthy()
      expect(screen.getByText('bob')).toBeTruthy()
      expect(screen.getByText('ss-single')).toBeTruthy()
    })
  })
})
