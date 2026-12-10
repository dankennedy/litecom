import type { Attachment, Event, FileRef, Mentions } from '../gen/litecom/v1/events_pb'

export type MessageKind = 'message' | 'joined' | 'left' | 'channel'

// A message as shown: a posted message with its later edits, deletion, reactions and replies
// applied, or a system line (someone joined, left, or changed the channel).
export interface MessageView {
  kind: MessageKind
  seq: bigint
  authorId: bigint
  createdAt: number
  clientMsgId: string
  text: string
  action: boolean
  senderName: string
  attachments: Attachment[]
  files: FileRef[]
  mentions?: Mentions
  threadRootSeq: bigint
  // A thread reply also shown in the channel.
  alsoInChannel: boolean
  edited: boolean
  deleted: boolean
  // Removed by the channel's retention period.
  expired: boolean
  pinned: boolean
  // emoji -> user ids, in first-reacted order
  reactions: Map<string, bigint[]>
  replyCount: number
  lastReplyAt: number
  // For system lines: the user who joined or left, or the new name and topic.
  subjectId?: bigint
  newName?: string
  newTopic?: string
}

// fold turns a channel's events (in seq order) into message views. Events may target messages
// that are not loaded (history loads backwards); those effects are skipped until the target is
// loaded and the channel is folded again.
export function fold(events: readonly Event[]): MessageView[] {
  const bySeq = new Map<bigint, MessageView>()
  const out: MessageView[] = []
  for (const ev of events) {
    const base = {
      seq: ev.seq,
      authorId: ev.authorId,
      createdAt: Number(ev.createdUnixMs),
      clientMsgId: ev.clientMsgId,
      text: '',
      action: false,
      senderName: '',
      attachments: [] as Attachment[],
      files: [] as FileRef[],
      threadRootSeq: ev.threadRootSeq,
      alsoInChannel: false,
      edited: false,
      deleted: false,
      expired: false,
      pinned: false,
      reactions: new Map<string, bigint[]>(),
      replyCount: 0,
      lastReplyAt: 0,
    }
    const body = ev.body
    switch (body.case) {
      case 'messagePosted': {
        const m: MessageView = {
          ...base,
          kind: 'message',
          text: body.value.text,
          action: body.value.action,
          senderName: body.value.senderName,
          attachments: body.value.attachments,
          files: body.value.files,
          mentions: body.value.mentions,
          alsoInChannel: body.value.alsoInChannel,
          expired: body.value.expired,
        }
        bySeq.set(ev.seq, m)
        out.push(m)
        if (ev.threadRootSeq !== 0n) {
          const root = bySeq.get(ev.threadRootSeq)
          if (root) {
            root.replyCount++
            root.lastReplyAt = m.createdAt
          }
        }
        break
      }
      case 'messageEdited': {
        const target = bySeq.get(body.value.targetSeq)
        if (target && !target.deleted && !target.expired) {
          target.text = body.value.text
          target.mentions = body.value.mentions
          target.edited = true
        }
        break
      }
      case 'messageDeleted': {
        const target = bySeq.get(body.value.targetSeq)
        if (target) {
          target.deleted = true
          target.pinned = false
          target.text = ''
          target.attachments = []
          target.files = []
          target.reactions.clear()
          if (target.threadRootSeq !== 0n) {
            const root = bySeq.get(target.threadRootSeq)
            if (root) root.replyCount--
          }
        }
        break
      }
      case 'reactionAdded': {
        const target = bySeq.get(body.value.targetSeq)
        if (target) {
          const users = target.reactions.get(body.value.emoji) ?? []
          if (!users.includes(ev.authorId)) users.push(ev.authorId)
          target.reactions.set(body.value.emoji, users)
        }
        break
      }
      case 'reactionRemoved': {
        const target = bySeq.get(body.value.targetSeq)
        const users = target?.reactions.get(body.value.emoji)
        if (target && users) {
          const left = users.filter((u) => u !== ev.authorId)
          if (left.length) target.reactions.set(body.value.emoji, left)
          else target.reactions.delete(body.value.emoji)
        }
        break
      }
      case 'messagePinned':
      case 'messageUnpinned': {
        const target = bySeq.get(body.value.targetSeq)
        if (target) target.pinned = body.case === 'messagePinned'
        break
      }
      case 'memberJoined':
        out.push({ ...base, kind: 'joined', subjectId: body.value.userId })
        break
      case 'memberLeft':
        out.push({ ...base, kind: 'left', subjectId: body.value.userId })
        break
      case 'channelUpdated':
        out.push({ ...base, kind: 'channel', newName: body.value.name, newTopic: body.value.topic })
        break
    }
  }
  return out
}
