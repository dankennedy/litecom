import { reactive } from 'vue'
import type { LitecomClient } from '../core/client'

// Bridges the framework-free core to Vue: components read client state inside computed()s that
// also read state.tick, so they recompute whenever the client reports a change.
export const state = reactive({ tick: 0 })

export function bind(client: LitecomClient): () => void {
  return client.subscribe(() => state.tick++)
}

export function displayName(client: LitecomClient, id: bigint): string {
  const u = client.users.get(id)
  return u?.displayName || u?.username || 'Unknown'
}
