export const feeds = {
  '/': { title: 'Все публикации', icon: 'home', apiPath: '/publications', access: 'public' },
  '/publications/me': {
    title: 'Мои публикации',
    icon: 'box',
    apiPath: '/publications/my',
    access: 'required',
  },
  '/drafts': {
    title: 'Черновики',
    icon: 'page',
    apiPath: '/publications/drafts',
    access: 'required',
  },
  '/favorites': {
    title: 'Сохранённое',
    icon: 'saved-outline',
    apiPath: '/publications/favorites',
    access: 'required',
  },
} as const

export type FeedPath = keyof typeof feeds
export type FeedContext = { wide: boolean }
