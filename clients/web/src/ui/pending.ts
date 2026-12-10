import type { Send } from '../gen/litecom/v1/frames_pb'
import type { MessageView } from '../core/fold'

// pendingViews shows queued posts as messages marked "sending".
export function pendingViews(sends: Send[], authorId: bigint, threadRootSeq: bigint): MessageView[] {
  return sends
    .filter((s) => s.body.case === 'messagePosted' && s.threadRootSeq === threadRootSeq)
    .map((s) => ({
      kind: 'message',
      seq: 0n,
      authorId,
      createdAt: Date.now(),
      clientMsgId: s.clientMsgId,
      text: s.body.case === 'messagePosted' ? s.body.value.text : '',
      action: false,
      senderName: '',
      attachments: [],
      files: s.body.case === 'messagePosted' ? s.body.value.files : [],
      threadRootSeq,
      alsoInChannel: s.body.case === 'messagePosted' && s.body.value.alsoInChannel,
      edited: false,
      deleted: false,
      expired: false,
      pinned: false,
      reactions: new Map(),
      replyCount: 0,
      lastReplyAt: 0,
    }))
}
