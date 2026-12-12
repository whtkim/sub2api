import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { nextTick } from 'vue'
import { createI18n } from 'vue-i18n'
import zh from '@/i18n/locales/zh'
import en from '@/i18n/locales/en'
import RedeemChannelSelect from '../RedeemChannelSelect.vue'

const { createChannel, showError } = vi.hoisted(() => ({ createChannel: vi.fn(), showError: vi.fn() }))
vi.mock('@/api/admin/redeem', () => ({ createChannel }))
vi.mock('@/stores/app', () => ({ useAppStore: () => ({ showError }) }))
beforeEach(() => {
  vi.clearAllMocks()
  createChannel.mockImplementation(async (name: string) => name)
})

let cleanup: (() => void) | undefined
afterEach(() => { cleanup?.(); document.body.innerHTML = '' })

function render(locale = 'zh', channels: string[] = []) {
  const wrapper = mount(RedeemChannelSelect, {
    props: { modelValue: '网站', channels },
    global: {
      plugins: [createI18n({ legacy: false, locale, messages: { zh, en } })],
      stubs: { Teleport: true }
    }
  })
  cleanup = () => wrapper.unmount()
  return wrapper
}

describe('RedeemChannelSelect', () => {
  it.each([['zh', ['网站', '淘宝', '闲鱼', '拼多多']], ['en', ['Website', 'Taobao', 'Xianyu', 'Pinduoduo']]])('shows all built-ins in %s and keeps stored values stable', async (locale, labels) => {
    const wrapper = render(locale as string)
    await wrapper.get('button').trigger('click')
    expect(wrapper.findAll('[role="option"]').map(o => o.text())).toEqual(labels)
    await wrapper.findAll('[role="option"]')[1].trigger('click')
    expect(wrapper.emitted('update:modelValue')?.[0]).toEqual(['淘宝'])
  })

  it('adds and selects a new channel, trims it, and prevents duplicate creation', async () => {
    const wrapper = render('zh', ['网站', '线下', '  线下  '])
    await wrapper.get('button').trigger('click')
    expect(wrapper.findAll('[role="option"]').map(o => o.text())).toEqual(['网站', '淘宝', '闲鱼', '拼多多', '线下'])
    const input = wrapper.get('input')
    expect(input.attributes('maxlength')).toBe('100')
    await input.setValue('  微信店铺  ')
    const addOption = wrapper.get('[role="option"]')
    expect(addOption.text()).toBe('添加渠道 "微信店铺"')
    await addOption.trigger('click')
    await flushPromises()
    expect(createChannel).toHaveBeenCalledWith('微信店铺')
    expect(wrapper.emitted('update:modelValue')?.[0]).toEqual(['微信店铺'])
    await wrapper.setProps({ modelValue: '微信店铺' })
    await wrapper.get('button').trigger('click')
    await wrapper.get('input').setValue('微信店铺')
    expect(wrapper.findAll('[role="option"]').map(o => o.text())).toEqual(['微信店铺'])
    await wrapper.get('[role="option"]').trigger('click')
    await wrapper.get('button').trigger('click')
    await wrapper.get('input').setValue('淘宝')
    expect(wrapper.findAll('[role="option"]').map(o => o.text())).toEqual(['淘宝'])
  })

  it('keeps the current selection if saving a custom channel fails', async () => {
    createChannel.mockRejectedValueOnce(new Error('offline'))
    const wrapper = render()
    await wrapper.get('button').trigger('click')
    await wrapper.get('input').setValue('新渠道')
    await wrapper.get('[role="option"]').trigger('click')
    await flushPromises()
    expect(wrapper.emitted('update:modelValue')).toBeUndefined()
    expect(showError).toHaveBeenCalledWith('新增渠道失败，请重试')
    expect(wrapper.get('button').text()).toContain('网站')
    expect(wrapper.get('button').attributes('disabled')).toBeUndefined()
  })

  it('recognizes English built-in labels without creating an English duplicate', async () => {
    const wrapper = render('en')
    await wrapper.get('button').trigger('click')
    await wrapper.get('input').setValue('website')
    expect(wrapper.findAll('[role="option"]').map(o => o.text())).toEqual(['Website'])
    await wrapper.get('input').setValue('  网站  ')
    expect(wrapper.findAll('[role="option"]').map(o => o.text())).toEqual(['Website'])
    await wrapper.get('input').trigger('keydown', { key: 'Enter' })
    await nextTick()
    expect(wrapper.emitted('update:modelValue')?.[0]).toEqual(['网站'])
  })
})
