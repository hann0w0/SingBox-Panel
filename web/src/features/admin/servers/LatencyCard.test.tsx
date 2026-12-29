import { cleanup, render, screen, waitFor } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { getServerLatency } from '../../../lib/api'
import type { LiveLatencyEvent, ServerLatencyResponse } from '../../../lib/types'
import LatencyCard from './LatencyCard'

vi.mock('../../../lib/api', async (original) => ({
  ...await original<typeof import('../../../lib/api')>(),
  getServerLatency: vi.fn(),
}))
vi.mock('./svgChart', async (original) => ({
  ...await original<typeof import('./svgChart')>(),
  useSvgChartSize: () => ({ width: 560, height: 180 }),
}))

beforeEach(() => {
  vi.resetAllMocks()
})

afterEach(() => {
  cleanup()
})

it('renders dynamic y-axis, midnight date tick, outage bands, and live SSE updates', async () => {
  const end = Date.parse('2026-12-29T06:25:00.000Z') // 14:25 Asia/Shanghai
  const start = end - 24 * 3600 * 1000
  const resp: ServerLatencyResponse = {
    range: '24h',
    window_start: new Date(start).toISOString(),
    window_end: new Date(end).toISOString(),
    bucket_sec: 480,
    series: [
      {
        task_id: 1,
        name: '上海电信',
        type: 'tcp',
        target: 'sh-ct-v4.ip.zstaticcdn.com:80',
        interval_sec: 60,
        latest_ms: 160,
        avg_ms: 160,
        min_ms: 155,
        max_ms: 165,
        loss_rate: 0.6,
        sample_count: 1440,
        points: [
          { time: new Date(start + 480_000).toISOString(), latency_ms: 158, min_ms: 152, max_ms: 164, p25_ms: 155, p75_ms: 161, loss: false, loss_rate: 0 },
          { time: new Date(start + 960_000).toISOString(), latency_ms: 160, min_ms: 154, max_ms: 168, p25_ms: 157, p75_ms: 163, loss: false, loss_rate: 0 },
          { time: new Date(start + 12 * 3600_000).toISOString(), latency_ms: 162, min_ms: 156, max_ms: 170, p25_ms: 159, p75_ms: 166, loss: false, loss_rate: 40 },
          { time: new Date(end - 60_000).toISOString(), latency_ms: 160, min_ms: 155, max_ms: 165, p25_ms: 158, p75_ms: 162, loss: false, loss_rate: 0 },
        ],
      },
    ],
  }

  vi.mocked(getServerLatency).mockResolvedValue(resp)

  const { container, rerender } = render(
    <MemoryRouter>
      <LatencyCard serverId={1} liveLatency={null} />
    </MemoryRouter>,
  )

  await waitFor(() => {
    expect(screen.getByText('上海电信')).toBeTruthy()
  })

  // Keeps 1d / 7d / 30d tabs.
  expect(screen.getByRole('tab', { name: '1天' })).toBeTruthy()
  expect(screen.getByRole('tab', { name: '7天' })).toBeTruthy()
  expect(screen.getByRole('tab', { name: '30天' })).toBeTruthy()

  // Dynamic Y-axis lifts above 0 ms when all points sit around 158-162 ms.
  const axisLabels = Array.from(container.querySelectorAll('.tr-axis-label')).map((el) => el.textContent)
  expect(axisLabels).not.toContain('0 ms')
  // Midnight tick on 24h view renders MM/DD (12/29) instead of 00:00.
  expect(axisLabels).toContain('12/29')

  // Partial loss renders a subtle dot on the curve and dual-layer smoke bands render.
  expect(container.querySelectorAll('.sh-lat-partial-dot').length).toBe(1)
  expect(container.querySelectorAll('.sh-lat-smoke-outer').length).toBeGreaterThanOrEqual(1)
  expect(container.querySelectorAll('.sh-lat-smoke-inner').length).toBeGreaterThanOrEqual(1)

  // Live SSE report from agent immediately switches the chip to "断线" and adds an outage band.
  const liveEvt: LiveLatencyEvent = {
    seq: 1,
    server_id: 1,
    samples: [{
      task_id: 1,
      time: new Date(end + 60_000).toISOString(),
      latency_ms: -1,
      loss: true,
    }],
  }
  rerender(
    <MemoryRouter>
      <LatencyCard serverId={1} liveLatency={liveEvt} />
    </MemoryRouter>,
  )

  await waitFor(() => {
    const chip = screen.getByRole('button', { name: /上海电信/ })
    expect(chip.className).toContain('is-down')
    expect(chip.textContent).toContain('断线')
  })
  expect(container.querySelectorAll('.sh-lat-outage-bridge').length).toBe(1)
  expect(container.querySelectorAll('.sh-lat-outage-dot').length).toBe(2)
})

it('ignores single-sample TCP retransmit max_ms outliers when scaling Y-axis', async () => {
  const end = Date.parse('2026-12-29T06:38:00.000Z')
  const start = end - 24 * 3600 * 1000
  const resp: ServerLatencyResponse = {
    range: '24h',
    window_start: new Date(start).toISOString(),
    window_end: new Date(end).toISOString(),
    bucket_sec: 480,
    series: [
      {
        task_id: 1,
        name: '上海电信',
        type: 'tcp',
        target: 'sh-ct-v4.ip.zstaticcdn.com:80',
        interval_sec: 60,
        latest_ms: 166,
        avg_ms: 166,
        min_ms: 162,
        max_ms: 1183,
        loss_rate: 1.5,
        sample_count: 1440,
        points: [
          { time: new Date(start + 480_000).toISOString(), latency_ms: 165, min_ms: 162, max_ms: 1183, p25_ms: 163, p75_ms: 166, loss: false, loss_rate: 6.3 },
          { time: new Date(start + 960_000).toISOString(), latency_ms: 166, min_ms: 162, max_ms: 1180, p25_ms: 164, p75_ms: 167, loss: false, loss_rate: 6.3 },
        ],
      },
    ],
  }

  vi.mocked(getServerLatency).mockResolvedValue(resp)

  const { container } = render(
    <MemoryRouter>
      <LatencyCard serverId={1} liveLatency={null} />
    </MemoryRouter>,
  )

  await waitFor(() => {
    expect(screen.getByText('上海电信')).toBeTruthy()
  })

  // Y-axis should stay tightly scaled around 140-200 ms, NOT blown up to 2000 ms.
  const axisLabels = Array.from(container.querySelectorAll('.tr-axis-label')).map((el) => el.textContent)
  expect(axisLabels).not.toContain('2000 ms')
  expect(axisLabels).not.toContain('1000 ms')
  expect(axisLabels).not.toContain('0 ms')
})
