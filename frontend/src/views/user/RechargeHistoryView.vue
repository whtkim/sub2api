<template>
  <AppLayout>
    <div class="space-y-4">
      <DataTable :columns="columns" :data="records" :loading="loading" row-key="id">
        <template #cell-number="{ value }"><span class="font-mono text-sm">{{ value }}</span></template>
        <template #cell-channel="{ row }">{{ channelLabel(row) }}</template>
        <template #cell-pay_amount="{ row }">{{ row.pay_amount === null ? '—' : money(row.pay_amount, row.currency) }}</template>
        <template #cell-credited_amount="{ value }">{{ money(value, 'USD') }}</template>
        <template #cell-recharged_at="{ value }">{{ new Date(value).toLocaleString(locale) }}</template>
        <template #empty><p class="py-8 text-center text-gray-500">{{ t('rechargeHistory.empty') }}</p></template>
      </DataTable>
      <Pagination v-if="pagination.total > 0" :page="pagination.page" :total="pagination.total" :page-size="pagination.page_size"
        @update:page="changePage" @update:pageSize="changePageSize" />
    </div>
  </AppLayout>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { paymentAPI, type RechargeRecord } from '@/api/payment'
import { useAppStore } from '@/stores'
import { redeemChannelLabel } from '@/utils/redeemChannels'
import AppLayout from '@/components/layout/AppLayout.vue'
import DataTable from '@/components/common/DataTable.vue'
import Pagination from '@/components/common/Pagination.vue'
import type { Column } from '@/components/common/types'

const { t, te, locale } = useI18n()
const appStore = useAppStore()
const records = ref<RechargeRecord[]>([])
const loading = ref(false)
const pagination = reactive({ page: 1, page_size: 20, total: 0 })
const columns = computed<Column[]>(() => [
  { key: 'number', label: t('rechargeHistory.number') },
  { key: 'channel', label: t('rechargeHistory.channel') },
  { key: 'pay_amount', label: t('rechargeHistory.payAmount') },
  { key: 'credited_amount', label: t('rechargeHistory.creditedAmount') },
  { key: 'recharged_at', label: t('rechargeHistory.rechargedAt') }
])
function channelLabel(record: RechargeRecord): string {
  if (record.source === 'redeem') {
    return t('rechargeHistory.redeemChannel', { channel: redeemChannelLabel(record.channel, t) || t('rechargeHistory.defaultChannel') })
  }
  const key = `payment.methods.${record.payment_type}`
  return te(key) ? t(key) : record.payment_type || t('rechargeHistory.unknownPayment')
}
function money(value: number, currency: string): string {
  return new Intl.NumberFormat(locale.value, { style: 'currency', currency, minimumFractionDigits: 2, maximumFractionDigits: 8 }).format(value)
}
// Ignore stale responses when pagination changes while a request is in flight.
let requestID = 0
async function fetchRecords() {
  const id = ++requestID
  loading.value = true
  try {
    const { data } = await paymentAPI.getRechargeHistory({ page: pagination.page, page_size: pagination.page_size })
    if (id !== requestID) return
    records.value = data.items || []
    pagination.total = data.total
  } catch {
    if (id === requestID) appStore.showError(t('rechargeHistory.loadFailed'))
  } finally {
    if (id === requestID) loading.value = false
  }
}
function changePage(page: number) { pagination.page = page; fetchRecords() }
function changePageSize(size: number) { pagination.page_size = size; pagination.page = 1; fetchRecords() }
onMounted(fetchRecords)
</script>
