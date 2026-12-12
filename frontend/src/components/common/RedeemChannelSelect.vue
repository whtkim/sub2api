<template>
  <Select id="redeem-channel" :model-value="modelValue" :options="options" searchable creatable
    create-only-when-missing :search-max-length="100" :disabled="saving"
    :placeholder="t('admin.redeem.channelPlaceholder')"
    :search-placeholder="t('admin.redeem.channelSearchPlaceholder')"
    :creatable-prefix="t('admin.redeem.addChannel')"
    :aria-label="t('admin.redeem.channel')"
    @change="selectChannel">
    <template #option="{ option, selected }">
      <span>{{ option.label }}</span>
      <Icon v-if="selected" name="check" size="sm" class="text-primary-500" />
    </template>
  </Select>
</template>

<script setup lang="ts">
import { computed, onUnmounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import Select from './Select.vue'
import { createChannel } from '@/api/admin/redeem'
import { useAppStore } from '@/stores/app'
import Icon from '@/components/icons/Icon.vue'
import { BUILTIN_REDEEM_CHANNELS, redeemChannelLabel } from '@/utils/redeemChannels'

const props = defineProps<{ modelValue: string; channels: string[] }>()
const emit = defineEmits<{
  (e: 'update:modelValue', value: string): void
  (e: 'saving', value: boolean): void
}>()
const { t } = useI18n()
const addedChannels = ref<string[]>([])
const saving = ref(false)
let active = true
onUnmounted(() => { active = false; emit('saving', false) })
const appStore = useAppStore()
const options = computed(() => [...new Set([
  ...BUILTIN_REDEEM_CHANNELS, ...props.channels, ...addedChannels.value, props.modelValue
].map(channel => channel.trim()).filter(Boolean))].map(value => ({ value, label: redeemChannelLabel(value, t) })))

async function selectChannel(value: string | number | boolean | null) {
  const channel = String(value ?? '').trim()
  if (!channel) return
  if (options.value.some(option => option.value === channel)) {
    emit('update:modelValue', channel)
    return
  }
  saving.value = true
  emit('saving', true)
  try {
    const saved = await createChannel(channel)
    if (!active) return
    addedChannels.value.push(saved)
    emit('update:modelValue', saved)
  } catch {
    if (active) appStore.showError(t('admin.redeem.failedToSaveChannel'))
  } finally {
    saving.value = false
    if (active) emit('saving', false)
  }
}
</script>
