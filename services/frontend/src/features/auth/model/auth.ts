import { useSyncExternalStore } from 'react'
import { api, getSession, setSession, subscribeToSession } from '../../../shared/api'
import type { Session } from '../../../shared/api'

export interface Credentials {
  email: string
  password: string
}

export interface Challenge {
  two_factor_required: true
  challenge_id: string
  two_factor_method: 'email' | 'totp'
}

export function useSession() {
  return useSyncExternalStore(subscribeToSession, getSession)
}

async function authenticate(path: string, data: object) {
  const result = await api<Session | Challenge>(path, {
    method: 'POST',
    body: JSON.stringify(data),
  })
  if ('access_token' in result) {
    setSession(result)
    return null
  }
  return result
}

export const login = (credentials: Credentials) => authenticate('/auth/login', credentials)

export const register = (credentials: Credentials & { name: string }) =>
  authenticate('/auth/register', credentials)

export const verifySecondFactor = (challenge_id: string, code: string) =>
  authenticate('/auth/verify-2fa', { challenge_id, code })

export async function logout() {
  await api('/auth/logout', { method: 'POST' }, 'required')
  setSession(null)
}
