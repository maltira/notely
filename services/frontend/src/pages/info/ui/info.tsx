import { Link, Navigate } from 'react-router-dom'
import { useSession } from '../../../features/auth'
import { updateAppearance } from '../../../shared/appearance'
import { Icon, ui } from '../../../shared/ui'
import styles from './info.module.scss'

const cards = [
  {
    title: 'Заполнить профиль',
    details: 'Добавьте имя, описание и аватар.',
    url: '/settings/profile',
    image: '/img/fill-profile.png',
  },
  {
    title: 'Создать публикацию',
    details: 'Напишите первую запись и опубликуйте её.',
    url: '/publication/create',
    image: '/img/create-pub.png',
  },
]
const faq = [
  [
    'Что такое Notely?',
    'Авторы делятся записями, а читатели находят публикации по темам и сохраняют понравившееся в избранное.',
  ],
  [
    'Кто может публиковать?',
    'Любой зарегистрированный пользователь. Черновик можно сохранить и закончить позже.',
  ],
  [
    'Как следить за авторами?',
    'Откройте профиль автора и подпишитесь. Его новые записи будут появляться в ленте подписок.',
  ],
]

export function GreetingPage() {
  const user = useSession()?.user
  if (!user) return <Navigate to="/login" replace />
  return (
    <section className={ui.section}>
      <header className={ui.heading}>
        <h1>{user.name}, добро пожаловать в Notely!</h1>
      </header>
      <div className={styles.cards}>
        {cards.map((card) => (
          <Link className={ui.panel} key={card.url} to={card.url}>
            <img src={card.image} alt="" />
            <h2>{card.title}</h2>
            <p className={ui.meta}>{card.details}</p>
          </Link>
        ))}
      </div>
      <div className={ui.actions}>
        <Link className={ui.button} to="/">
          К публикациям
        </Link>
        <Link
          className={ui.button}
          to="/"
          onClick={() => updateAppearance({ greetingHidden: true })}
        >
          Скрыть приветствие
        </Link>
      </div>
    </section>
  )
}

export function AboutPage() {
  const user = useSession()?.user
  return (
    <main className={styles.aboutPage}>
      <nav className={styles.aboutNav} aria-label="Notely">
        <Link to="/">Notely!</Link>
        {user ? (
          <Link className={ui.button} to="/">
            К публикациям
          </Link>
        ) : (
          <Link className={ui.button} to="/login">
            Войти в аккаунт
          </Link>
        )}
      </nav>
      <section className={ui.section + ' ' + styles.aboutContent}>
        <header className={styles.about}>
          <Icon name="energy" />
          <h1>Больше информации о нас</h1>
          <p>
            Notely помогает авторам публиковать записи, а читателям находить интересные материалы и
            подписываться на авторов.
          </p>
        </header>
        {faq.map(([question, answer]) => (
          <details className={ui.panel + ' ' + styles.faq} key={question}>
            <summary>{question}</summary>
            <p>{answer}</p>
          </details>
        ))}
      </section>
    </main>
  )
}
