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

it('shows stable avg_ms while online and updates live via SSE when agent reports', async () => {
  const end = Date.parse('2026-12-29T06:25:00.000Z')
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
        latest_ms: 200,
        avg_ms: 150,
        min_ms: 145,
        max_ms: 200,
        loss_rate: 0.6,
        sample_count: 1440,
        points: [
          { time: new Date(start + 480_000).toISOString(), latency_ms: 149, loss: false },
          { time: new Date(end - 60_000).toISOString(), latency_ms: 151, loss: false },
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

  // Displays stable avg_ms (150 ms), not single-probe spike (200 ms), and renders pure polylines without smoke.
  const chip = screen.getByRole('button', { name: /上海电信/ })
  expect(chip.textContent).toContain('150 ms')
  expect(container.querySelectorAll('polyline').length).toBe(1)

  // Live SSE outage report updates chip immediately to "超时".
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
    expect(screen.getByRole('button', { name: /上海电信/ }).textContent).toContain('超时')
  })
})

it('renders a circle marker for a single-point non-loss segment and preserves chart on refresh failure', async () => {
  const end = Date.parse('2026-12-29T06:25:00.000Z')
  const start = end - 24 * 3600 * 1000
  const resp: ServerLatencyResponse = {
    range: '24h',
    window_start: new Date(start).toISOString(),
    window_end: new Date(end).toISOString(),
    bucket_sec: 480,
    series: [
      {
        task_id: 2,
        name: '北京联通',
        type: 'tcp',
        target: 'bj-cu.example.com:80',
        interval_sec: 60,
        latest_ms: 42,
        avg_ms: 42,
        min_ms: 42,
        max_ms: 42,
        loss_rate: 0,
        sample_count: 1,
        points: [
          { time: new Date(end - 60_000).toISOString(), latency_ms: 42, loss: false },
        ],
      },
    ],
  }

  vi.mocked(getServerLatency)
    .mockResolvedValueOnce(resp)
    .mockRejectedValueOnce(new Error('latency refresh failed'))

  const { container } = render(
    <MemoryRouter>
      <LatencyCard serverId={1} liveLatency={null} />
    </MemoryRouter>,
  )

  await waitFor(() => expect(screen.getByText('北京联通')).toBeTruthy())
  expect(container.querySelectorAll('polyline').length).toBe(0)
  expect(container.querySelectorAll('circle').length).toBeGreaterThanOrEqual(1)

  // Trigger a same-range foreground refresh; failure should keep existing chart visible alongside error banner
  window.dispatchEvent(new Event('online'))

  expect(await screen.findByText('latency refresh failed')).toBeTruthy()
  expect(screen.getByText('北京联通')).toBeTruthy()
})
