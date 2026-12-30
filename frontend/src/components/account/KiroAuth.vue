<template>
  <div class="space-y-4">
    <label class="block">
      <span class="input-label">{{ t('admin.accounts.oauth.authMethod') }}</span>
      <select v-model="method" class="input" :disabled="busy" @change="reset">
        <option value="builder-id">AWS Builder ID</option>
        <option value="identity-center">IAM Identity Center</option>
        <option value="google">Google</option>
        <option value="github">GitHub</option>
        <option value="cognito">Cognito</option>
        <option value="json">{{ label('manual') }}</option>
      </select>
    </label>
    <template v-if="method === 'json'">
      <textarea v-model="raw" rows="6" class="input font-mono text-xs" autocomplete="off" spellcheck="false"
        :placeholder="label('example')" :aria-label="label('manual')" />
      <button class="btn btn-primary" type="button" :disabled="busy || !raw.trim()" @click="importJSON">{{ label('save') }}</button>
    </template>
    <template v-else-if="!session">
      <label class="block"><span class="input-label">{{ label('region') }}</span>
        <input v-model.trim="region" class="input" placeholder="us-east-1" :disabled="busy" />
      </label>
      <label v-if="method === 'identity-center'" class="block"><span class="input-label">AWS Start URL</span>
        <input v-model.trim="startURL" class="input" type="url" placeholder="https://example.awsapps.com/start" :disabled="busy" />
      </label>
      <button type="button" class="btn btn-primary" :disabled="busy || !region || (method === 'identity-center' && !startURL)" @click="start">
        {{ busy ? t('common.loading') : label('start') }}
      </button>
    </template>
    <template v-else>
      <div v-if="session.user_code" class="font-mono text-lg select-all">{{ session.user_code }}</div>
      <a class="btn btn-primary" :href="session.auth_url" target="_blank" rel="noopener noreferrer">{{ label('open') }}</a>
      <p class="text-sm text-gray-500" role="status">{{ label('waiting') }}</p>
      <div v-if="social" class="flex gap-2">
        <input v-model.trim="callback" class="input min-w-0" :placeholder="label('callback')" autocomplete="off" />
        <button type="button" class="btn btn-secondary shrink-0" :disabled="busy || !callback" @click="complete">{{ t('admin.accounts.oauth.completeAuth') }}</button>
      </div>
      <button type="button" class="btn btn-secondary" :disabled="busy" @click="reset">{{ t('common.cancel') }}</button>
    </template>
    <p v-if="error" role="alert" class="text-sm text-red-600">{{ error }}</p>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import * as api from '@/api/admin/kiro'

const props = defineProps<{ proxyId?: number | null, save: (credentials: Record<string, unknown>) => Promise<void> }>()
const { t } = useI18n()
const label = (key: string) => t('admin.accounts.kiro.' + key)
const method = ref<'json' | api.KiroDeviceAuthRequest['auth_type'] | api.KiroSocialAuthRequest['provider']>('builder-id')
const social = computed(() => ['google','github','cognito'].includes(method.value))
const region = ref('us-east-1')
const startURL = ref('')
const raw = ref('')
const callback = ref('')
const session = ref<api.KiroDeviceAuthResponse>()
const busy = ref(false)
const error = ref('')
let timer: ReturnType<typeof setTimeout> | undefined
let generation = 0

function discard(id: string) {
  void api.cancelSession(id).catch(() => {})
}
function reset() {
  generation++
  clearTimeout(timer)
  if (session.value) discard(session.value.session_id)
  session.value = undefined
  raw.value = callback.value = error.value = ''
  busy.value = false
}
onBeforeUnmount(reset)

async function importJSON() {
  error.value = ''
  busy.value = true
  try {
    const obj = JSON.parse(raw.value)
    const data = obj.credentials ?? obj
    const credentials: Record<string, unknown> = {}
    for (const key of ['access_token','refresh_token','client_id','client_secret','client_secret_expires_at','auth_method','region','profile_arn','expires_at','uuid','model_mapping']) {
      const value = data[key] ?? data[key.replace(/_([a-z])/g, (_, ch) => ch.toUpperCase())]
      if (value != null) credentials[key] = value
    }
    credentials.region ||= data.ssoRegion || 'us-east-1'
    credentials.auth_method ||= credentials.client_id ? 'builder-id' : 'social'
    if (![credentials.access_token,credentials.refresh_token].some(v => typeof v === 'string' && v.trim())) throw new Error()
    await props.save(credentials)
  } catch {
    error.value = label('invalid')
  } finally {
    busy.value = false
  }
}

async function start() {
  reset()
  const seq = generation
  const kind = method.value
  if (kind === 'json') return
  busy.value = true
  const common = { region: region.value, proxy_id: props.proxyId ?? undefined }
  try {
    const result = kind === 'builder-id' || kind === 'identity-center'
      ? await api.startDeviceAuth({ ...common, auth_type: kind, start_url: kind === 'identity-center' ? startURL.value : undefined })
      : await api.startSocialAuth({ ...common, provider: kind, redirect_uri: 'http://127.0.0.1:49153/oauth/callback' })
    if (seq !== generation) return discard(result.session_id)
    session.value = result
    schedule()
  } catch {
    if (seq === generation) error.value = label('failed')
  } finally {
    if (seq === generation) busy.value = false
  }
}
function schedule() {
  timer = setTimeout(() => check(false), Math.max(2, session.value?.interval_seconds || 5) * 1000)
}
function complete() {
  void check(true)
}
async function check(manual: boolean) {
  const id = session.value?.session_id
  if (!id || busy.value) return
  clearTimeout(timer)
  const seq = generation
  busy.value = true
  try {
    const status = manual ? await api.completeSocialAuth({ session_id: id, callback_or_code: callback.value }) : await api.getSession(id)
    if (seq !== generation) return
    if (status.status === 'pending') return schedule()
    if (status.status !== 'completed' || !status.credentials) throw new Error()
    reset()
    busy.value = true
    try { await props.save(status.credentials) } finally { busy.value = false }
  } catch {
    if (seq !== generation) return
    reset()
    error.value = label('failed')
  } finally {
    if (seq === generation) busy.value = false
  }
}
</script>
