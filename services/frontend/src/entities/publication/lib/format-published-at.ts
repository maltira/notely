const dateFormat = new Intl.DateTimeFormat('ru-RU', { dateStyle: 'short' })
const timeFormat = new Intl.DateTimeFormat('ru-RU', { hour: '2-digit', minute: '2-digit' })

export function formatPublishedAt(value: string) {
  const date = new Date(value)
  const today = new Date()
  const dateLabel = dateFormat.format(date)
  const timeLabel = timeFormat.format(date)
  for (const label of ['Сегодня', 'Вчера', 'Позавчера']) {
    if (dateFormat.format(today) === dateLabel) return label + ' ' + timeLabel
    today.setDate(today.getDate() - 1)
  }
  return timeLabel + ' ' + dateLabel
}
