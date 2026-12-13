import { useEffect, useState } from 'react'
import { Avatar, ui } from '../../../shared/ui'
import type { User } from '../../../shared/api'
import { updateSessionUser } from '../../../shared/api'
import { editAccount, uploadAvatar } from '../api/account'
import { ActionForm } from './forms'

const presets = { burger: 'Бургер', chicken: 'Курица', croissant: 'Круассан', sushi: 'Суши' }

async function squareAvatar(url: string, zoom: number) {
  const image = new Image()
  image.src = url
  await image.decode()
  const result = document.createElement('canvas')
  result.width = 480
  result.height = 480
  const context = result.getContext('2d')
  if (!context) throw new Error('Не удалось подготовить аватар.')
  const crop = Math.min(image.naturalWidth, image.naturalHeight) / zoom
  context.drawImage(
    image,
    (image.naturalWidth - crop) / 2,
    (image.naturalHeight - crop) / 2,
    crop,
    crop,
    0,
    0,
    480,
    480,
  )
  return new Promise<Blob>((resolve, reject) =>
    result.toBlob((blob) =>
      blob ? resolve(blob) : reject(new Error('Не удалось обрезать изображение.')),
    ),
  )
}

export function Profile({ user, reload }: { user: User; reload: () => Promise<void> }) {
  const [preset, setPreset] = useState<string>()
  const [file, setFile] = useState<string>()
  const [zoom, setZoom] = useState(1)
  const [error, setError] = useState('')
  useEffect(
    () => () => {
      if (file) URL.revokeObjectURL(file)
    },
    [file],
  )
  return (
    <ActionForm
      label="Сохранить профиль"
      submit={async (values) => {
        const payload: Record<string, FormDataEntryValue | string | null> = {
          name: values.get('name'),
          description: values.get('description'),
        }
        if (file) payload.avatar_media_id = await uploadAvatar(await squareAvatar(file, zoom))
        else if (preset !== undefined) payload.avatar_url = preset
        const saved = await editAccount<{ user: User }>('/profile', 'PATCH', payload)
        updateSessionUser(saved.user)
        setFile(undefined)
        setPreset(undefined)
        await reload()
        return 'Профиль сохранён.'
      }}
    >
      <label>
        Имя
        <input name="name" required minLength={2} maxLength={64} defaultValue={user.name} />
      </label>
      <label>
        О себе
        <textarea name="description" maxLength={500} defaultValue={user.description} />
      </label>
      <div className={ui.actions} aria-label="Предпросмотр аватара">
        <div style={{ overflow: 'hidden', borderRadius: 'var(--radius-round)' }}>
          <div style={{ transform: file ? 'scale(' + zoom + ')' : undefined }}>
            <Avatar name={user.name} src={file ?? preset ?? user.avatar_url} />
          </div>
        </div>
      </div>
      <label>
        Загрузить аватар
        <input
          type="file"
          accept="image/jpeg,image/png,image/webp,image/gif"
          onChange={(event) => {
            const selected = event.currentTarget.files?.[0]
            event.currentTarget.value = ''
            if (!selected) return
            if (selected.size > 5 * 1024 * 1024) {
              setError('Выберите изображение размером до 5 МБ.')
              return
            }
            setError('')
            setZoom(1)
            setFile(URL.createObjectURL(selected))
          }}
        />
      </label>
      {file && (
        <label>
          Масштаб обрезки
          <input
            type="range"
            min={1}
            max={3}
            step={0.05}
            value={zoom}
            onChange={(event) => setZoom(Number(event.target.value))}
          />
        </label>
      )}
      {error && (
        <p role="alert" className={ui.error}>
          {error}
        </p>
      )}
      <div className={ui.actions} aria-label="Готовые аватары">
        {Object.entries(presets).map(([name, label]) => {
          const path = '/img/avatars/' + name + '.jpg'
          return (
            <button
              type="button"
              aria-label={label}
              key={name}
              aria-pressed={!file && (preset ?? user.avatar_url) === path}
              onClick={() => {
                setFile(undefined)
                setPreset(path)
              }}
            >
              <Avatar name={name} src={path} />
            </button>
          )
        })}
        <button
          type="button"
          onClick={() => {
            setFile(undefined)
            setPreset('')
          }}
        >
          Убрать аватар
        </button>
      </div>
    </ActionForm>
  )
}
