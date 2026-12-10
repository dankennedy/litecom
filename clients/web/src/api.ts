// REST calls for sign-in, invites and avatars. Realtime traffic goes through the core client.
export interface Session {
  token: string
  userId: string
}

const SESSION_KEY = 'litecom.session'

export function loadSession(): Session | null {
  try {
    return JSON.parse(localStorage.getItem(SESSION_KEY) ?? 'null') as Session | null
  } catch {
    return null
  }
}

export function saveSession(s: Session | null) {
  if (s) localStorage.setItem(SESSION_KEY, JSON.stringify(s))
  else localStorage.removeItem(SESSION_KEY)
}

export class ApiError extends Error {}

async function call<T>(path: string, body: unknown, token?: string, method = 'POST'): Promise<T> {
  const res = await fetch(path, {
    method,
    headers: { 'Content-Type': 'application/json', Accept: 'application/json', ...(token ? { Authorization: `Bearer ${token}` } : {}) },
    body: body === undefined ? undefined : JSON.stringify(body),
  })
  const data = (await res.json().catch(() => ({}))) as T & { message?: string }
  if (!res.ok) throw new ApiError(data.message || `Request failed (${res.status})`)
  return data
}

interface AuthResponse {
  sessionToken: string
  user: { id: string }
}

const toSession = (r: AuthResponse): Session => ({ token: r.sessionToken, userId: r.user.id })

export const api = {
  login: (username: string, password: string) => call<AuthResponse>('/v1/auth/login', { username, password }).then(toSession),
  setup: (setupToken: string, username: string, displayName: string, password: string) =>
    call<AuthResponse>('/v1/auth/setup', { setupToken, username, displayName, password }).then(toSession),
  register: (inviteToken: string, username: string, displayName: string, password: string) =>
    call<AuthResponse>('/v1/auth/register', { inviteToken, username, displayName, password }).then(toSession),
  lookupInvite: (inviteToken: string) => call<{ email: string }>('/v1/invites/lookup', { inviteToken }),
  logout: (token: string) => call('/v1/auth/logout', {}, token).catch(() => {}),
  createInvite: (token: string, email: string) => call<{ inviteUrl: string; emailed?: boolean }>('/v1/invites', { email }, token),
  async uploadAvatar(token: string, file: File) {
    const res = await fetch('/v1/users/me/avatar', { method: 'POST', headers: { Authorization: `Bearer ${token}`, 'Content-Type': file.type, Accept: 'application/json' }, body: file })
    if (!res.ok) throw new ApiError(((await res.json().catch(() => ({}))) as { message?: string }).message || 'Upload failed')
  },
}

// Avatars need the session, so they are fetched and shown as blob URLs (Q-31), cached by
// user and version.
const avatarCache = new Map<string, Promise<string>>()

export function avatarURL(token: string, userId: bigint, version: bigint, size: 64 | 256 = 64): Promise<string> {
  const key = `${userId}/${version}/${size}`
  let p = avatarCache.get(key)
  if (!p) {
    p = fetch(`/v1/avatars/${userId}/${size}?v=${version}`, { headers: { Authorization: `Bearer ${token}` } })
      .then((r) => (r.ok ? r.blob() : Promise.reject(new Error('avatar'))))
      .then((b) => URL.createObjectURL(b))
    p.catch(() => avatarCache.delete(key))
    avatarCache.set(key, p)
  }
  return p
}
