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

// Passkeys use the browser's WebAuthn JSON helpers (parse*OptionsFromJSON and toJSON), which
// current Chrome, Edge, Firefox and Safari provide; passkeysSupported says whether they are here.
type JSONCredentialAPI = typeof PublicKeyCredential & {
  parseCreationOptionsFromJSON(o: unknown): PublicKeyCredentialCreationOptions
  parseRequestOptionsFromJSON(o: unknown): PublicKeyCredentialRequestOptions
}
const PKC = () => globalThis.PublicKeyCredential as JSONCredentialAPI | undefined

export function passkeysSupported(): boolean {
  const pkc = PKC()
  return !!pkc && isSecureContext && typeof pkc.parseCreationOptionsFromJSON === 'function'
}

interface Ceremony {
  sessionId: string
  options: { publicKey: unknown }
}

const credentialJSON = (c: Credential | null) => {
  if (!c) throw new ApiError('No passkey was chosen.')
  return (c as PublicKeyCredential & { toJSON(): unknown }).toJSON()
}

export interface PasskeyInfo {
  id: string
  name: string
  createdUnixMs: number
  lastUsedUnixMs?: number
}

export const passkeys = {
  async register(token: string, name: string) {
    const c = await call<Ceremony>('/v1/passkeys/register/begin', {}, token)
    const cred = await navigator.credentials.create({ publicKey: PKC()!.parseCreationOptionsFromJSON(c.options.publicKey) })
    await fetch('/v1/passkeys/register/finish', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', Authorization: `Bearer ${token}` },
      body: JSON.stringify({ sessionId: c.sessionId, name, credential: credentialJSON(cred) }),
    }).then(async (r) => {
      if (!r.ok) throw new ApiError(((await r.json().catch(() => ({}))) as { message?: string }).message || 'The passkey was not saved.')
    })
  },
  async signIn(): Promise<Session> {
    const c = await call<Ceremony>('/v1/passkeys/login/begin', {})
    const cred = await navigator.credentials.get({ publicKey: PKC()!.parseRequestOptionsFromJSON(c.options.publicKey) })
    return call<AuthResponse>('/v1/passkeys/login/finish', { sessionId: c.sessionId, credential: credentialJSON(cred) }).then(toSession)
  },
  async list(token: string): Promise<PasskeyInfo[]> {
    const r = await fetch('/v1/passkeys', { headers: { Authorization: `Bearer ${token}` } })
    return r.ok ? ((await r.json()) as PasskeyInfo[]) : []
  },
  remove: (token: string, id: string) => fetch(`/v1/passkeys/${id}`, { method: 'DELETE', headers: { Authorization: `Bearer ${token}` } }),
}

// Integrations, for admins. Bodies are the protocol's JSON form (int64 values as strings).
export interface Integration {
  id: string
  name: string
  channelId?: string
  url?: string
  triggerWords?: string[]
  description?: string
  usage?: string
}

const authed = (token: string) => ({ Authorization: `Bearer ${token}`, Accept: 'application/json' })

export const integrations = {
  async list(token: string, kind: 'incoming' | 'outgoing' | 'commands' | 'bots'): Promise<Integration[]> {
    const r = await fetch(`/v1/integrations/${kind}`, { headers: authed(token) })
    if (!r.ok) return []
    const body = (await r.json()) as { webhooks?: Integration[]; commands?: Integration[]; bots?: (Integration & { displayName: string; username: string })[] }
    return body.webhooks ?? body.commands ?? body.bots?.map((b) => ({ ...b, name: `${b.displayName} (@${b.username})` })) ?? []
  },
  botToken: (token: string, id: string, revoke: boolean) =>
    fetch(`/v1/integrations/bots/${id}/token`, { method: revoke ? 'DELETE' : 'POST', headers: authed(token) }).then(async (r) =>
      r.status === 200 ? ((await r.json()) as { token: string }).token : '',
    ),
  create: <T>(token: string, kind: 'incoming' | 'outgoing' | 'commands' | 'bots', body: unknown) => call<T>(`/v1/integrations/${kind}`, body, token),
  remove: (token: string, kind: 'incoming' | 'outgoing' | 'commands', id: string) =>
    fetch(`/v1/integrations/${kind}/${id}`, { method: 'DELETE', headers: authed(token) }),
}

export interface UploadedFile {
  id: string
  name: string
  size: string
  mimeType: string
  width?: number
  height?: number
  hasPreview?: boolean
}

// uploadFile sends one file, reporting progress (0 to 1); XMLHttpRequest because fetch cannot
// report upload progress.
export function uploadFile(token: string, file: File, onProgress: (fraction: number) => void): Promise<UploadedFile> {
  return new Promise((resolve, reject) => {
    const xhr = new XMLHttpRequest()
    xhr.open('POST', `/v1/files?name=${encodeURIComponent(file.name)}`)
    xhr.setRequestHeader('Authorization', `Bearer ${token}`)
    xhr.setRequestHeader('Accept', 'application/json')
    xhr.upload.onprogress = (e) => e.lengthComputable && onProgress(e.loaded / e.total)
    xhr.onload = () => {
      const body = JSON.parse(xhr.responseText || '{}') as { file?: UploadedFile; message?: string }
      if (xhr.status === 201 && body.file) resolve(body.file)
      else reject(new ApiError(body.message || `Upload failed (${xhr.status})`))
    }
    xhr.onerror = () => reject(new ApiError('Upload failed: the server could not be reached.'))
    xhr.send(file)
  })
}

// fileURL fetches a file (or its preview) with the session, cached as a blob URL.
const fileCache = new Map<string, Promise<string>>()
export function fileURL(token: string, id: string, preview: boolean): Promise<string> {
  const key = `${id}/${preview}`
  let p = fileCache.get(key)
  if (!p) {
    p = fetch(`/v1/files/${id}${preview ? '/preview' : ''}`, { headers: { Authorization: `Bearer ${token}` } })
      .then((r) => (r.ok ? r.blob() : Promise.reject(new Error('file'))))
      .then((b) => URL.createObjectURL(b))
    p.catch(() => fileCache.delete(key))
    fileCache.set(key, p)
  }
  return p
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
