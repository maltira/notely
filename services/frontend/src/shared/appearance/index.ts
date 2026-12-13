import { useSyncExternalStore } from 'react'

type Theme = 'system' | 'light' | 'dark'
const storedTheme = localStorage.getItem('notely.theme')
let appearance = {
  theme: (storedTheme === 'light' || storedTheme === 'dark' ? storedTheme : 'system') as Theme,
  wide: localStorage.getItem('notely.feed.layout') === 'single',
  greetingHidden: localStorage.getItem('notely.greeting.hidden') === 'true',
}
const listeners = new Set<() => void>()

export function applyTheme() {
  document.documentElement.dataset.theme = appearance.theme
}

function subscribe(listener: () => void) {
  listeners.add(listener)
  return () => {
    listeners.delete(listener)
  }
}

export function useAppearance() {
  return useSyncExternalStore(subscribe, () => appearance)
}

export function updateAppearance(update: Partial<typeof appearance>) {
  appearance = { ...appearance, ...update }
  localStorage.setItem('notely.theme', appearance.theme)
  localStorage.setItem('notely.feed.layout', appearance.wide ? 'single' : 'multi')
  localStorage.setItem('notely.greeting.hidden', String(appearance.greetingHidden))
  applyTheme()
  listeners.forEach((notify) => notify())
}
