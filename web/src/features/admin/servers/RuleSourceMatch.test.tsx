import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { RuleForm } from './RoutingForms'
import { createRule, updateRule } from '../../../lib/api'
import type { RouteRule } from '../../../lib/types'

vi.mock('../../../lib/api', () => ({
  createRule: vi.fn(), updateRule: vi.fn(), createOutbound: vi.fn(), updateOutbound: vi.fn(),
  listSharedRuleSets: vi.fn(async () => [
    { id: 1, tag: 'geoip-cn', type: 'remote', format: 'binary', url: 'https://example.com/cn.srs' },
  ]),
  errMsg: (e: Error) => e.message,
  isCanceledRequest: () => false,
}))
vi.mock('../../../lib/configApply', () => ({
  applyWithToast: async (_key: string, action: () => Promise<unknown>) => { await action(); return true },
  showConfigApplyResult: vi.fn(),
}))

beforeEach(() => {
  vi.stubGlobal('matchMedia', () => ({ matches: false, addListener: vi.fn(), removeListener: vi.fn(), addEventListener: vi.fn(), removeEventListener: vi.fn() }))
  vi.stubGlobal('ResizeObserver', class { observe() {} unobserve() {} disconnect() {} })
  Element.prototype.scrollIntoView = vi.fn()
})
afterEach(() => { cleanup(); vi.unstubAllGlobals(); vi.clearAllMocks() })

const sourceRejectRule: RouteRule = {
  id: 8, server_id: 1, sort: -10, enabled: true, outbound: 'block', remark: '禁止 CN 客户端',
  match: { action: 'reject', inbound: ['dmit-in'], rule_set: ['geoip-cn'], rule_set_ip_cidr_match_source: true },
}

function renderRule(rule: RouteRule | null = null) {
  return render(<RuleForm serverId={1} rule={rule} outboundTags={['direct', 'alice-hk-home']} inboundTags={['dmit-in']}
    users={[{ id: 2, name: 'alice', auth_user: '__singbox_panel_user__:2:abcdef' }]}
    ruleSets={[{ id: 1, tag: 'geoip-cn', type: 'remote', format: 'binary', url: 'https://example.com/cn.srs' }]}
    open onClose={vi.fn()} onSaved={vi.fn()} />)
}

describe('rule-set IP match direction', () => {
  it('creates an auth_user rule for a private exit', async () => {
    const privateRule: RouteRule = {
      id: 9, server_id: 1, sort: -10, enabled: true, outbound: 'alice-hk-home', remark: 'alice',
      match: { action: 'route', auth_user: ['__singbox_panel_user__:2:abcdef'] },
    }
    renderRule(privateRule)
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await waitFor(() => expect(updateRule).toHaveBeenCalledWith(1, 9, expect.objectContaining({
      outbound: 'alice-hk-home',
      match: expect.objectContaining({
        action: 'route',
        auth_user: ['__singbox_panel_user__:2:abcdef'],
      }),
    })))
  })

  it('keeps legacy rules on destination IP', async () => {
    renderRule({ ...sourceRejectRule, match: { action: 'reject', rule_set: ['geoip-cn'] } })
    expect((await screen.findByRole('radio', { name: '目标 IP' })).getAttribute('aria-checked')).toBe('true')
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await waitFor(() => expect(updateRule).toHaveBeenCalled())
    expect(vi.mocked(updateRule).mock.calls[0][2].match).not.toHaveProperty('rule_set_ip_cidr_match_source')
  })

  it('defaults to destination IP and creates a source-IP rejection for the selected inbound', async () => {
    renderRule()
    expect(screen.queryByLabelText('规则集 IP 匹配方向')).toBeNull()
    fireEvent.click(screen.getByRole('combobox', { name: /动作/ }))
    fireEvent.click(await screen.findByRole('option', { name: /reject/ }))
    await screen.findByRole('combobox', { name: '拒绝方式' })
    fireEvent.click(screen.getByRole('combobox', { name: '条件字段' }))
    fireEvent.click(await screen.findByRole('option', { name: /inbound/ }))
    fireEvent.click(await screen.findByRole('combobox', { name: '入站来源' }))
    fireEvent.click(await screen.findByRole('option', { name: 'dmit-in' }))
    fireEvent.click(screen.getByRole('button', { name: '添加条件' }))
    const condSelects = screen.getAllByRole('combobox', { name: '条件字段' })
    fireEvent.click(condSelects[1])
    fireEvent.click(await screen.findByRole('option', { name: /rule_set/ }))
    expect((await screen.findByRole('radio', { name: '目标 IP' })).getAttribute('aria-checked')).toBe('true')
    fireEvent.click(screen.getByRole('combobox', { name: '规则集' }))
    fireEvent.click(await screen.findByRole('option', { name: 'geoip-cn' }))
    fireEvent.click(screen.getByRole('radio', { name: '来源 IP' }))
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await waitFor(() => expect(createRule).toHaveBeenCalledWith(1, expect.objectContaining({
      outbound: 'block', match: { action: 'reject', method: 'default', inbound: ['dmit-in'], rule_set: ['geoip-cn'], rule_set_ip_cidr_match_source: true },
    })))
  })

  it.each([false, true])('preserves an edited source rule unless destination IP is selected (%s)', async (switchToTarget) => {
    renderRule(sourceRejectRule)
    expect((await screen.findByRole('radio', { name: '来源 IP' })).getAttribute('aria-checked')).toBe('true')
    if (switchToTarget) fireEvent.click(screen.getByRole('radio', { name: '目标 IP' }))
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await waitFor(() => expect(updateRule).toHaveBeenCalled())
    const match = vi.mocked(updateRule).mock.calls[0][2].match!
    expect(match.rule_set).toEqual(['geoip-cn'])
    expect(match.rule_set_ip_cidr_match_source).toBe(switchToTarget ? undefined : true)
  })

  it('drops the source flag when the rule-set condition is removed', async () => {
    renderRule(sourceRejectRule)
    await screen.findByRole('radio', { name: '来源 IP' })
    fireEvent.click(screen.getByRole('button', { name: '移除rule_set' }))
    expect(screen.queryByLabelText('规则集 IP 匹配方向')).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await waitFor(() => expect(updateRule).toHaveBeenCalled())
    const match = vi.mocked(updateRule).mock.calls[0][2].match!
    expect(match).not.toHaveProperty('rule_set')
    expect(match).not.toHaveProperty('rule_set_ip_cidr_match_source')
    expect(match.inbound).toEqual(['dmit-in'])
  })

  it('keeps the stored remark and enabled state without exposing them as fields', async () => {
    renderRule({ ...sourceRejectRule, enabled: false, remark: '禁止 CN 客户端' })
    // 备注与启用已从表单移除，编辑时不得把它们当作可编辑字段渲染。
    expect(screen.queryByLabelText('备注')).toBeNull()
    expect(screen.queryByLabelText('启用')).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: '保存' }))
    await waitFor(() => expect(updateRule).toHaveBeenCalled())
    const body = vi.mocked(updateRule).mock.calls[0][2]
    expect(body.enabled).toBe(false)
    expect(body.remark).toBe('禁止 CN 客户端')
  })
})
