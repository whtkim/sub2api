import { flushPromises, mount } from '@vue/test-utils'
import { describe, expect, it, vi } from 'vitest'
import { proxiesAPI } from '@/api/admin/proxies'
import XrayDialog from '../XrayDialog.vue'

vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))
vi.mock('@/stores/app', () => ({ useAppStore: () => ({ showSuccess: vi.fn(), showError: vi.fn() }) }))
vi.mock('@/api/admin/proxies', () => ({
  proxiesAPI: {
    importXray: vi.fn().mockResolvedValue({ created: 1 }),
    xraySubscriptions: vi.fn().mockResolvedValue([{ id: 7, name: 'test', refreshed_at: '2026-01-01' }]),
    refreshXray: vi.fn().mockResolvedValue({ updated: 1 })
  }
}))

function dialog() {
  return mount(XrayDialog, {
    global: { stubs: { BaseDialog: { template: '<div><slot /></div>' }, Icon: true } }
  })
}

describe('XrayDialog', () => {
  it('clears links after successful import and updates the proxy list', async () => {
    const wrapper = dialog()
    await wrapper.get('textarea').setValue('trojan://test@example.com:443')
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(proxiesAPI.importXray).toHaveBeenCalledWith({ links: 'trojan://test@example.com:443' })
    expect(wrapper.get('textarea').element.value).toBe('')
    expect(wrapper.emitted('changed')).toHaveLength(1)
  })

  it('requests separate approval for unverified AnyTLS and resets it when the input changes', async () => {
    const wrapper = dialog()
    const text = wrapper.get('textarea')
    const form = wrapper.get('form')
    await text.setValue('encoded')
    const error = new Error('invalid Xray subscription or node list (unverified AnyTLS on line 1)')
    vi.mocked(proxiesAPI.importXray).mockRejectedValueOnce(error).mockRejectedValueOnce(error)
    await form.trigger('submit')
    await flushPromises()
    await wrapper.get('input[type=checkbox]').setValue(true)
    await form.trigger('submit')
    await flushPromises()
    expect(proxiesAPI.importXray).toHaveBeenLastCalledWith({ links: 'encoded', allow_unverified_anytls: true })
    await text.setValue('changed')
    expect(wrapper.find('input[type=checkbox]').exists()).toBe(false)
    await form.trigger('submit')
    await flushPromises()
    expect(proxiesAPI.importXray).toHaveBeenLastCalledWith({ links: 'changed' })
  })

  it('refreshes a feed by ID without loading its secret URL', async () => {
    const wrapper = dialog()
    await wrapper.findAll('button')[1].trigger('click')
    await flushPromises()
    expect(wrapper.get('section').text()).toContain('test')
    await wrapper.get('section button').trigger('click')
    await flushPromises()
    expect(proxiesAPI.refreshXray).toHaveBeenCalledWith(7)
    expect(wrapper.emitted('changed')).toHaveLength(1)
  })
})
