import { flushPromises, mount } from '@vue/test-utils'
import { describe, expect, it, vi } from 'vitest'
import KiroAuth from '../KiroAuth.vue'
import * as api from '@/api/admin/kiro'

vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))
vi.mock('@/api/admin/kiro', () => ({
  startDeviceAuth: vi.fn(async () => ({ session_id: 'test', auth_url: 'https://example.com', user_code: 'code' })),
  cancelSession: vi.fn(async () => ({ cancelled: true }))
}))

describe('KiroAuth', () => {
  it('normalizes JSON and excludes unrelated fields', async () => {
    const save = vi.fn(async () => {})
    const wrapper = mount(KiroAuth, { props: { save } })
    await wrapper.get('select').setValue('json')
    await wrapper.get('textarea').setValue('{"refreshToken":"test","unrelated":true}')
    await wrapper.get('button').trigger('click')
    expect(save).toHaveBeenCalledWith({ refresh_token: 'test', region: 'us-east-1', auth_method: 'social' })
    wrapper.unmount()
  })

  it('passes the account proxy and cancels on close', async () => {
    const wrapper = mount(KiroAuth, { props: { proxyId: 8, save: vi.fn() } })
    await wrapper.get('button').trigger('click')
    await flushPromises()
    expect(api.startDeviceAuth).toHaveBeenCalledWith(expect.objectContaining({ proxy_id: 8, auth_type: 'builder-id' }))
    expect(wrapper.text()).toContain('code')
    wrapper.unmount()
    expect(api.cancelSession).toHaveBeenCalledWith('test')
  })
})
