import { api, jsonRequest } from '../../../shared/api'
import type { User } from '../../../shared/api'

export type Preferences = {
  on_new_subscriber: boolean
  on_new_publication: boolean
  on_publication_favorited: boolean
  sound_enabled: boolean
}
export type Account = { user: User; notification_preferences: Preferences | null }
export type LoginSession = {
  id: string
  ip: string
  device_name: string
  user_agent: string
  is_current: boolean
  last_used_at: string
}

export function editAccount<T = { message: string }>(path: string, method: string, body?: object) {
  return api<T>('/settings' + path, jsonRequest(method, body), 'required')
}

export async function uploadAvatar(file: Blob) {
  const data = new FormData()
  data.append('file', file, 'avatar.png')
  data.append('purpose', 'avatar')
  const response = await api<{ media: { id: string } }>(
    '/media/upload',
    { method: 'POST', body: data },
    'required',
  )
  return response.media.id
}
