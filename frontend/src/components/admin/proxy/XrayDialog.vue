<template>
  <BaseDialog :show="true" :title="t('admin.proxies.xray.title')" @close="!busy && emit('close')">
    <div class="mb-4 flex gap-4 border-b border-gray-200 dark:border-dark-600">
      <button
        v-for="mode in modes" :key="mode" class="border-b-2 pb-2 text-sm font-medium"
        :class="tab === mode ? 'border-primary-500 text-primary-600' : 'border-transparent text-gray-500'"
        :disabled="busy" @click="tab = mode"
      >{{ t('admin.proxies.xray.' + mode) }}</button>
    </div>
    <form class="space-y-4" @submit.prevent="submit">
      <label v-if="tab === 'links'" class="block">
        <span class="input-label">{{ t('admin.proxies.xray.formats') }}</span>
        <textarea v-model.trim="links" class="input font-mono text-sm" rows="6" required
          autocomplete="off" spellcheck="false" :disabled="busy" placeholder="vless://…" />
      </label>
      <template v-else>
        <label class="block">
          <span class="input-label">{{ t('admin.proxies.xray.name') }}</span>
          <input v-model.trim="name" class="input" required maxlength="100" :disabled="busy" />
        </label>
        <label class="block">
          <span class="input-label">{{ t('admin.proxies.xray.source') }}</span>
          <input v-model.trim="source" class="input" type="password" required autocomplete="off"
            pattern="https://.+" placeholder="https://…" :disabled="busy" />
        </label>
      </template>
      <label v-if="needsApproval && tab === 'links'" class="flex items-start gap-2 text-sm text-amber-700 dark:text-amber-400">
        <input v-model="allowUnverified" type="checkbox" class="mt-1" :disabled="busy" />
        <span>{{ t('admin.proxies.xray.confirmUnverified') }}</span>
      </label>
      <div class="flex justify-end">
        <button type="submit" class="btn btn-primary" :disabled="busy">
          <Icon :name="busy ? 'refresh' : 'plus'" size="sm" class="mr-2" :class="{ 'animate-spin': busy }" />
          {{ t(tab === 'links' ? 'admin.proxies.xray.import' : 'admin.proxies.xray.save') }}
        </button>
      </div>
    </form>
    <section v-if="tab === 'feed' && feeds.length" class="mt-6">
      <h3 class="input-label">{{ t('admin.proxies.xray.schedule') }}</h3>
      <div v-for="feed in feeds" :key="feed.id"
        class="flex flex-wrap items-center gap-2 border-t border-gray-200 py-3 dark:border-dark-600">
        <div class="min-w-0 flex-1 text-sm">
          <p class="break-all font-medium">{{ feed.name }}</p>
          <p class="text-xs text-gray-500">{{ new Date(feed.refreshed_at).toLocaleString() }}</p>
          <p v-if="feed.failed" class="text-xs text-red-500">{{ t('admin.proxies.xray.failed') }}</p>
        </div>
        <button class="btn btn-secondary btn-sm" :disabled="busy" @click="refresh(feed.id)">
          <Icon name="refresh" size="sm" class="mr-1" />{{ t('admin.proxies.xray.refresh') }}
        </button>
        <button class="btn btn-sm text-red-600" :disabled="busy" @click="remove(feed)">
          {{ t('admin.proxies.xray.remove') }}
        </button>
      </div>
    </section>
  </BaseDialog>
</template>

<script setup lang="ts">
import { ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { proxiesAPI, type XrayResult, type XraySubscription } from '@/api/admin/proxies'
import BaseDialog from '@/components/common/BaseDialog.vue'
import Icon from '@/components/icons/Icon.vue'
import { useAppStore } from '@/stores/app'

const emit = defineEmits<{ close: []; changed: [] }>()
const { t } = useI18n()
const app = useAppStore()
const modes = ['links', 'feed'] as const
const tab = ref<(typeof modes)[number]>('links')
const links = ref('')
const name = ref('')
const source = ref('')
const needsApproval = ref(false)
const allowUnverified = ref(false)
watch([tab, links], () => {
  needsApproval.value = false
  allowUnverified.value = false
})
const busy = ref(false)
const feeds = ref<XraySubscription[]>([])

async function load() {
  try {
    feeds.value = await proxiesAPI.xraySubscriptions()
  } catch {
    app.showError(t('admin.proxies.xray.error'))
  }
}

watch(tab, mode => { if (mode === 'feed') void load() })

async function run(action: () => Promise<XrayResult | void>) {
  if (busy.value) return
  busy.value = true
  try {
    const result = await action()
    if (result) {
      app.showSuccess(t('admin.proxies.xray.result', { ...result }))
      emit('changed')
    }
  } catch (err) {
    const message = (err as { message?: string })?.message ?? ''
    const line = message.match(/line (\d+)\)/)?.[1]
    if (message.includes('TOTP_ENCRYPTION_KEY')) {
      app.showError(t('admin.proxies.xray.key'))
    } else if (line && message.includes('unverified AnyTLS')) {
      needsApproval.value = tab.value === 'links'
      app.showError(t(needsApproval.value ? 'admin.proxies.xray.unverified' : 'admin.proxies.xray.unverifiedFeed', { line }))
    } else if (line) {
      const reason = message.includes('unsupported protocol') ? 'unsupported'
        : message.includes('duplicate node name') ? 'duplicate' : 'invalid'
      app.showError(t('admin.proxies.xray.' + reason, { line }))
    } else {
      app.showError(t('admin.proxies.xray.error'))
    }
  } finally {
    if (tab.value === 'feed') await load()
    busy.value = false
  }
}

function submit() {
  void run(async () => {
    const result = await proxiesAPI.importXray(tab.value === 'links'
      ? { links: links.value, ...(allowUnverified.value ? { allow_unverified_anytls: true } : {}) }
      : { name: name.value, source: source.value })
    if (tab.value === 'links') links.value = ''
    else name.value = source.value = ''
    return result
  })
}

function refresh(id: number) {
  void run(() => proxiesAPI.refreshXray(id))
}

function remove(feed: XraySubscription) {
  if (window.confirm(t('admin.proxies.xray.confirm', { name: feed.name }))) {
    void run(() => proxiesAPI.unsubscribeXray(feed.id))
  }
}
</script>
