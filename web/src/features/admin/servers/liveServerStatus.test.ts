import { describe, expect, it } from 'vitest'
import { mergeServerLiveStatus } from './liveServerStatus'
import type { Server } from '../../../lib/types'

const baseServer = {
  id: 1,
  name: 'hk',
  address: '1.2.3.4',
  online: true,
  load1: 0.1,
  agent_version: '1.0.24',
  agent_has_update: true,
  agent_latest_version: '1.0.25',
  singbox_installed: true,
  singbox_version: '1.11.0',
  singbox_active: true,
  singbox_has_update: true,
  singbox_latest_version: '1.12.0',
  config_dirty: true,
} as Server

describe('mergeServerLiveStatus', () => {
  it('merges config_dirty and agent/sing-box version updates without clobbering unrelated fields', () => {
    const next = mergeServerLiveStatus(baseServer, {
      server_id: 1,
      config_dirty: false,
      agent_version: '1.0.25',
      agent_has_update: false,
      agent_latest_version: '',
      singbox_installed: true,
      singbox_version: '1.12.0',
      singbox_uptime: 7200,
      singbox_has_update: false,
      singbox_latest_version: '',
    })

    expect(next.config_dirty).toBe(false)
    expect(next.agent_version).toBe('1.0.25')
    expect(next.agent_has_update).toBe(false)
    expect(next.agent_latest_version).toBe('')
    expect(next.singbox_version).toBe('1.12.0')
    expect(next.singbox_uptime).toBe(7200)
    expect(next.singbox_has_update).toBe(false)
    expect(next.load1).toBe(0.1)
    expect(next.online).toBe(true)
  })
})
