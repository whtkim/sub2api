import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import zh from '@/i18n/locales/zh'
import en from '@/i18n/locales/en'
import RechargeHistoryView from '../RechargeHistoryView.vue'
import Pagination from '@/components/common/Pagination.vue'

const { getRechargeHistory, showError } = vi.hoisted(() => ({ getRechargeHistory: vi.fn(), showError: vi.fn() }))
vi.mock('@/api/payment', () => ({ paymentAPI: { getRechargeHistory } }))
vi.mock('@/stores', () => ({ useAppStore: () => ({ showError }) }))

function render(locale = 'zh') {
  return mount(RechargeHistoryView, {
    global: {
      plugins: [createI18n({ legacy: false, locale, messages: { zh, en } })],
      stubs: {
        AppLayout: { template: '<div><slot /></div>' },
        Icon: true,
        DataTable: {
          props: ['columns', 'data'],
          template: `<table><thead><tr><th v-for="c in columns" :key="c.key">{{ c.label }}</th></tr></thead>
            <tbody><tr v-for="row in data" :key="row.id"><td v-for="c in columns" :key="c.key">
            <slot :name="'cell-' + c.key" :row="row" :value="row[c.key]">{{ row[c.key] }}</slot></td></tr></tbody></table>`
        }
      }
    }
  })
}
const item = { id: 'redeem-1', number: 'SC26121216001', source: 'redeem', channel: '淘宝', payment_type: 'redeem_code', pay_amount: 10.12345678, currency: 'CNY', credited_amount: 10.12345678, recharged_at: '2026-12-12T00:00:00Z' }

describe('RechargeHistoryView', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    getRechargeHistory.mockResolvedValue({ data: { items: [item, { ...item, id: 'payment-2', number: 'SC26121216002', source: 'payment', payment_type: 'alipay', currency: 'CNY', pay_amount: 75, credited_amount: 12 }, { ...item, id: 'redeem-3', channel: '' }], total: 101 } })
  })

  it.each([['zh', '淘宝-兑换码', '默认-兑换码', '支付宝'], ['en', 'Taobao-Redeem Code', 'Default-Redeem Code', 'Alipay']])('renders both sources and channels in %s', async (locale, named, fallback, payment) => {
    const wrapper = render(locale)
    await flushPromises()
    const rows = wrapper.findAll('tbody tr')
    expect(rows[0].text()).toContain(named)
    expect(rows[0].findAll('td')[0].text()).toBe('SC26121216001')
    expect(rows[0].findAll('td')[2].text()).toContain('10.12345678')
    expect(rows[0].findAll('td')[2].text()).toMatch(/[¥￥]/)
    expect(rows[0].findAll('td')[3].text()).toContain('$')
    expect(rows[0].findAll('td')[3].text()).toContain('10.12345678')
    expect(rows[1].text()).toContain('SC26121216002')
    expect(rows[1].text()).toContain(payment)
    expect(rows[1].text()).toContain('75.00')
    expect(rows[2].text()).toContain(fallback)
    expect(wrapper.findAll('th')).toHaveLength(5)
    expect(getRechargeHistory).toHaveBeenCalledWith({ page: 1, page_size: 20 })
    wrapper.unmount()
  })

  it('requests pagination from the server and reports errors', async () => {
    const wrapper = render()
    await flushPromises()
    wrapper.getComponent(Pagination).vm.$emit('update:page', 2)
    await flushPromises()
    expect(getRechargeHistory).toHaveBeenLastCalledWith({ page: 2, page_size: 20 })
    wrapper.getComponent(Pagination).vm.$emit('update:pageSize', 50)
    await flushPromises()
    expect(getRechargeHistory).toHaveBeenLastCalledWith({ page: 1, page_size: 50 })
    getRechargeHistory.mockRejectedValueOnce(new Error('offline'))
    wrapper.getComponent(Pagination).vm.$emit('update:page', 2)
    await flushPromises()
    expect(showError).toHaveBeenCalledWith('加载充值记录失败')
    expect(wrapper.text()).toContain('SC26121216001')
    wrapper.unmount()
  })
})
