export const BUILTIN_REDEEM_CHANNELS = ['网站', '淘宝', '闲鱼', '拼多多'] as const

const channelKeys: Record<string, string> = {
  网站: 'website',
  淘宝: 'taobao',
  闲鱼: 'xianyu',
  拼多多: 'pinduoduo'
}

// Persist stable values regardless of the administrator's display language.
export function redeemChannelLabel(channel: string, t: (key: string) => string): string {
  const key = channelKeys[channel]
  return key ? t(`redeemChannels.${key}`) : channel
}
