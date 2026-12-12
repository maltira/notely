export class ApiError extends Error {
  constructor(
    readonly status: number,
    message: string,
  ) {
    super(message)
  }
}

export interface User {
  id: string
  name: string
  email: string
  avatar_url?: string
  description?: string
  role?: 'user' | 'admin'
  is_block?: boolean
  two_factor_method?: 'none' | 'email' | 'totp'
  last_visit_at?: string
}

export interface Session {
  user: User
  access_token: string
}

let session: Session | null = null
let refreshRequest: Promise<Session | null> | undefined
const listeners = new Set<() => void>()

export const getSession = () => session

export function subscribeToSession(listener: () => void) {
  listeners.add(listener)
  return () => {
    listeners.delete(listener)
  }
}

export function setSession(nextSession: Session | null) {
  session = nextSession
  listeners.forEach((listener) => listener())
}

async function send<T>(path: string, options?: RequestInit, token?: string): Promise<T> {
  const headers = new Headers(options?.headers)
  if (typeof options?.body === 'string') headers.set('Content-Type', 'application/json')
  if (token) headers.set('Authorization', 'Bearer ' + token)

  const response = await fetch('/api/v1' + path, { ...options, headers })
  if (!response.ok) {
    const body = await response.json().catch(() => undefined)
    throw new ApiError(response.status, body?.error ?? 'Не удалось выполнить запрос')
  }

  return response.json() as Promise<T>
}

export function refreshSession() {
  if (!refreshRequest) {
    const previousSession = session
    refreshRequest = send<Session>('/auth/refresh', { method: 'POST' })
      .catch((error: unknown) => {
        if (error instanceof ApiError && (error.status === 401 || error.status === 403)) return null
        throw error
      })
      .then((nextSession) => {
        if (session === previousSession) setSession(nextSession)
        return session
      })
      .finally(() => {
        refreshRequest = undefined
      })
  }

  return refreshRequest
}

export function updateSessionUser(user: User) {
  if (session?.user.id === user.id) setSession({ ...session, user })
}

export function jsonRequest(method: string, body?: object) {
  return { method, body: body ? JSON.stringify(body) : undefined }
}

export type Access = 'public' | 'optional' | 'required'

export async function api<T>(path: string, options?: RequestInit, access: Access = 'public') {
  if (access === 'public') return send<T>(path, options)

  const token = session?.access_token
  if (access === 'required' && !token) throw new ApiError(401, 'Войдите в аккаунт')

  try {
    return await send<T>(path, options, token)
  } catch (error) {
    if (!(error instanceof ApiError) || error.status !== 401 || !token || options?.signal?.aborted)
      throw error
    const current = session?.access_token !== token ? session : await refreshSession()
    if (!current && access === 'required') throw error
    return send<T>(path, options, current?.access_token)
  }
}
