// «Смотреть онлайн» on «Поиск» (searchBlocks, adds: false): the titles of
// x/app/search as poster cards, by the page's filter, without what the
// library has; nothing at all when there is nothing to say.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { render, screen, within } from '@testing-library/react'
import { MemoryRouter } from 'react-router'
import { WatchOnline } from '../WatchOnline'
import { resetAvailableForTests } from '../ways'

const json = (b: unknown, status = 200) => new Response(JSON.stringify(b), { status, headers: { 'Content-Type': 'application/json' } })
const title = (kind: string, tmdbId: number, name: string, more: object = {}) => ({ kind, tmdbId, title: name, year: 2021, poster: '', inLibrary: false, ...more })

const TITLES = [
  title('movie', 1, 'Дюна', { poster: 'https://images.example.test/p.jpg' }),
  title('series', 2, 'Дюна: Пророчество', { year: undefined }),
  title('movie', 3, 'Дюна из медиатеки', { inLibrary: true, libraryItemId: 8 }),
]

type Search = (q: string, signal: AbortSignal | undefined) => Response | Promise<Response>

function serve({ available = true, search = (() => json({ titles: TITLES })) as Search } = {}) {
  const asked: { q: string; signal?: AbortSignal }[] = []
  vi.stubGlobal(
    'fetch',
    vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = new URL(String(input), 'http://app.test')
      if (url.pathname.endsWith('/x/available')) return json({ available })
      if (url.pathname === '/api/addons/online/x/app/search') {
        const q = url.searchParams.get('q') ?? ''
        const signal = init?.signal ?? undefined
        asked.push({ q, signal })
        return search(q, signal)
      }
      return json({})
    }),
  )
  return asked
}

type Props = { q: string; scope?: Parameters<typeof WatchOnline>[0]['scope'] }
const block = ({ q, scope = 'all' }: Props) => (
  <MemoryRouter>
    <WatchOnline q={q} scope={scope} text={q} nothing />
  </MemoryRouter>
)
const settle = () => new Promise((r) => setTimeout(r, 30))
const shelf = () => screen.findByRole('region', { name: 'Смотреть онлайн' })
const links = async () => (await within(await shelf()).findAllByRole('link')).map((a) => a.getAttribute('href'))

describe('WatchOnline', () => {
  beforeEach(() => resetAvailableForTests())
  afterEach(() => vi.unstubAllGlobals())

  it('cards open the title pages; a title the library has is left out', async () => {
    serve()
    render(block({ q: 'Дюна' }))
    expect(await links()).toEqual(['/title/movie/1', '/title/series/2'])
    expect(screen.getByRole('link', { name: /^Дюна ?2021$/ })).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Дюна: Пророчество' })).toBeInTheDocument()
    expect((await shelf()).querySelector('img')).toHaveAttribute('src', 'https://images.example.test/p.jpg')
  })

  it('«Фильмы» and «Сериалы» narrow the answer without asking again', async () => {
    const asked = serve()
    const view = render(block({ q: 'Дюна', scope: 'movies' }))
    expect(await links()).toEqual(['/title/movie/1'])
    view.rerender(block({ q: 'Дюна', scope: 'series' }))
    expect(await links()).toEqual(['/title/series/2'])
    expect(asked).toHaveLength(1)
  })

  it.each(['music', 'books', 'audiobooks', 'comics'] as const)('nothing and no request under «%s»', async (scope) => {
    const asked = serve()
    const view = render(block({ q: 'Дюна', scope }))
    await settle()
    expect(view.container).toBeEmptyDOMElement()
    expect(asked).toEqual([])
  })

  it('a pasted link draws nothing and is not sent', async () => {
    const asked = serve()
    const view = render(block({ q: 'https://example.test/v/1' }))
    await settle()
    expect(view.container).toBeEmptyDOMElement()
    expect(asked).toEqual([])
  })

  it('nothing while the way is off', async () => {
    const asked = serve({ available: false })
    const view = render(block({ q: 'Дюна' }))
    await settle()
    expect(view.container).toBeEmptyDOMElement()
    expect(asked).toEqual([])
  })

  it.each([
    ['nothing found', () => json({ titles: [] })],
    ['only what the library has', () => json({ titles: [TITLES[2]] })],
    ['a failed search', () => json({ error: 'нет' }, 500)],
  ])('%s draws nothing', async (_, search) => {
    const asked = serve({ search })
    const view = render(block({ q: 'Дюна' }))
    await vi.waitFor(() => expect(asked).toHaveLength(1))
    await vi.waitFor(() => expect(view.container).toBeEmptyDOMElement())
  })

  it('a skeleton while the answer is on its way', async () => {
    serve({ search: () => new Promise<Response>(() => {}) })
    render(block({ q: 'Дюна' }))
    expect(await screen.findByRole('status')).toHaveAttribute('aria-busy', 'true')
  })

  it('a new query aborts the old request, and its late answer is not shown', async () => {
    let late!: (r: Response) => void
    const asked = serve({
      search: (q) => (q === 'Дю' ? new Promise<Response>((r) => (late = r)) : json({ titles: [TITLES[0]] })),
    })
    const view = render(block({ q: 'Дю' }))
    await vi.waitFor(() => expect(asked).toHaveLength(1))
    view.rerender(block({ q: 'Дюна' }))
    expect(await links()).toEqual(['/title/movie/1'])
    expect(asked[0]!.signal?.aborted).toBe(true)
    late(json({ titles: [TITLES[1]] }))
    await settle()
    expect(await links()).toEqual(['/title/movie/1'])
  })
})
