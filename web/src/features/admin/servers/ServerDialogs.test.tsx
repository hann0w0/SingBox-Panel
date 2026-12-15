import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { Form } from '../../../components/kit'
import { ConfigEditorModal, InstallSingboxModal } from './ServerDialogs'

vi.mock('../../../lib/api', () => ({
  getSingboxReleases: vi.fn().mockResolvedValue({
    stable: '1.14.7',
    beta: '1.15.0-alpha.16',
    stable_versions: ['1.14.7', '1.14.6'],
    beta_versions: ['1.15.0-alpha.16', '1.15.0-alpha.15'],
  }),
}))

afterEach(cleanup)

it('shows offline configuration as a read-only preview without applying it', () => {
  render(<ConfigEditorModal open loading={false} saving={false} preview text={'{"inbounds":[]}'} onText={vi.fn()} onCancel={vi.fn()} onSave={vi.fn()} />)
  expect(screen.getByRole('heading', { name: '配置预览（未下发）' })).toBeTruthy()
  expect((screen.getByRole('textbox', { name: 'config.json' }) as HTMLTextAreaElement).readOnly).toBe(true)
  expect(screen.queryByRole('button', { name: '校验并下发' })).toBeNull()
})

it('keeps the host configuration editable when online', () => {
  render(<ConfigEditorModal open loading={false} saving={false} text={'{"inbounds":[]}'} onText={vi.fn()} onCancel={vi.fn()} onSave={vi.fn()} />)
  expect((screen.getByRole('textbox', { name: 'config.json' }) as HTMLTextAreaElement).readOnly).toBe(false)
  expect(screen.getByRole('button', { name: '校验并下发' })).toBeTruthy()
  expect(screen.queryByRole('button', { name: '重置为面板生成' })).toBeNull()
})

it('shows the reset-overlay button only when hasOverlay is true and invokes onResetOverlay after confirmation', () => {
  const onResetOverlay = vi.fn()
  render(<ConfigEditorModal open loading={false} saving={false} hasOverlay text={'{"inbounds":[]}'} onText={vi.fn()} onCancel={vi.fn()} onSave={vi.fn()} onResetOverlay={onResetOverlay} />)
  const resetBtn = screen.getByRole('button', { name: '重置为面板生成' })
  fireEvent.click(resetBtn)
  fireEvent.click(screen.getByRole('button', { name: '确认重置' }))
  expect(onResetOverlay).toHaveBeenCalledTimes(1)
})

it('shows only stable/beta tracks and a version selector without install method options', async () => {
  function Harness() {
    const [form] = Form.useForm()
    return <InstallSingboxModal open form={form} onCancel={vi.fn()} onConfirm={vi.fn()} />
  }
  render(<Harness />)
  expect(screen.getByText('版本渠道')).toBeTruthy()
  expect(screen.getByText('正式版')).toBeTruthy()
  expect(screen.getByText('测试版')).toBeTruthy()
  expect(screen.queryByText('安装方式')).toBeNull()
  expect(screen.queryByText('官方 APT 源')).toBeNull()

  await waitFor(() => {
    expect(screen.getByText('最新 (1.14.7)')).toBeTruthy()
  })
  fireEvent.click(screen.getByText('测试版'))
  await waitFor(() => {
    expect(screen.getByText('最新 (1.15.0-alpha.16)')).toBeTruthy()
  })
})
