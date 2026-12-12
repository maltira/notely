import { useEffect, useEffectEvent } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { api, jsonRequest } from '../../../shared/api'

export type Notification = {
  id: string
  actor_id: string
  actor?: { name: string; avatar_url?: string }
  type: 'new_subscriber' | 'new_publication' | 'publication_favorited'
  entity_id: string
  payload?: { publication_title?: string; title?: string }
  is_read: boolean
  created_at: string
}
export type NotificationPreferences = {
  on_new_subscriber: boolean
  on_new_publication: boolean
  on_publication_favorited: boolean
  sound_enabled: boolean
}

export function useNotificationSocket(userID: string, sound: boolean) {
  const cache = useQueryClient()
  const soundEnabled = useEffectEvent(() => sound)
  useEffect(() => {
    const abort = new AbortController()
    const countKey = ['notification-count', userID]
    const listKey = ['notifications', userID]
    let socket: WebSocket | undefined
    let timer: number | undefined
    let delay = 1000
    let audio: AudioContext | undefined

    function enableAudio() {
      if (!soundEnabled() || !window.AudioContext) return
      audio ??= new AudioContext()
      void audio.resume().catch(() => undefined)
    }

    function play() {
      if (!soundEnabled() || audio?.state !== 'running') return
      const tone = audio.createOscillator()
      const volume = audio.createGain()
      tone.frequency.value = 620
      volume.gain.setValueAtTime(0.065, audio.currentTime)
      volume.gain.exponentialRampToValueAtTime(0.001, audio.currentTime + 0.18)
      tone.connect(volume).connect(audio.destination)
      tone.start()
      tone.stop(audio.currentTime + 0.18)
    }

    function retry() {
      if (abort.signal.aborted) return
      timer = window.setTimeout(() => void connect(), delay)
      delay = Math.min(delay * 2, 30000)
    }

    async function connect() {
      try {
        const { ticket } = await api<{ ticket: string }>(
          '/ws/ticket',
          { ...jsonRequest('POST'), signal: abort.signal },
          'required',
        )
        if (abort.signal.aborted) return
        const endpoint = new URL('/ws', window.location.href)
        endpoint.protocol = endpoint.protocol === 'https:' ? 'wss:' : 'ws:'
        endpoint.searchParams.set('ticket', ticket)
        socket = new WebSocket(endpoint)
        socket.onopen = () => {
          delay = 1000
          void cache.invalidateQueries({ queryKey: listKey })
          void cache.invalidateQueries({ queryKey: countKey })
        }
        socket.onmessage = (event) => {
          if (abort.signal.aborted || typeof event.data !== 'string') return
          try {
            const message = JSON.parse(event.data)
            if (message.type === 'connected' || message.type === 'unread_count') {
              if (typeof message.unread_count === 'number')
                cache.setQueryData(countKey, { unread_count: message.unread_count })
              if (message.type === 'unread_count')
                void cache.invalidateQueries({ queryKey: listKey })
            }
            if (message.type === 'notification') {
              play()
              void cache.invalidateQueries({ queryKey: listKey })
              void cache.invalidateQueries({ queryKey: countKey })
            }
          } catch {
            // пропускаем сообщения неизвестного формата
          }
        }
        socket.onclose = retry
      } catch {
        retry()
      }
    }

    window.addEventListener('pointerdown', enableAudio)
    window.addEventListener('keydown', enableAudio)
    void connect()
    return () => {
      abort.abort()
      window.clearTimeout(timer)
      socket?.close()
      window.removeEventListener('pointerdown', enableAudio)
      window.removeEventListener('keydown', enableAudio)
      if (audio) void audio.close().catch(() => undefined)
    }
  }, [cache, userID])
}
