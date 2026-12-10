import type { LitecomClient } from '../core/client'
import type { Event } from '../gen/litecom/v1/events_pb'
import { ChannelKind, NotifyLevel } from '../gen/litecom/v1/types_pb'
import { displayName } from './store'

// Desktop notifications for new messages while the tab is hidden or another channel is open,
// following each channel's notify level (Q-44). Only when the user has granted permission.
export function watchNotifications(client: LitecomClient, isViewing: (channelId: bigint) => boolean): () => void {
  return client.onEvent((ev: Event) => {
    if (typeof Notification === 'undefined' || Notification.permission !== 'granted') return
    if (ev.body.case !== 'messagePosted' || ev.authorId === client.user?.id) return
    if (isViewing(ev.channelId) && document.visibilityState === 'visible') return
    const ch = client.channels.get(ev.channelId)
    if (!ch) return
    const level = ch.membership.notifyLevel || NotifyLevel.ALL
    const direct = ch.membership.channel?.kind === ChannelKind.DIRECT
    const notify = level === NotifyLevel.ALL ? direct || client.mentionsMe(ev) : level === NotifyLevel.MENTIONS && client.mentionsMe(ev)
    if (!notify) return
    const from = ev.body.value.senderName || displayName(client, ev.authorId)
    const where = direct ? from : `${from} in #${ch.membership.channel?.name}`
    new Notification(where, { body: ev.body.value.text.slice(0, 200), tag: `${ev.channelId}` })
  })
}
