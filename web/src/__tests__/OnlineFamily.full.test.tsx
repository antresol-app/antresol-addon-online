// «Продолжить на TV» and «Моя отметка» on the web:
//   - the online player sends the title to a TV of the house once the server
//     gave the play ref of what plays (`sendRef`); without it there is no button;
//   - the picker, for a profile whose place a Family wrote over its own mark,
//     offers «Продолжить с 1:05 · Семья» and «Моя отметка · С1 Э2 0:43».
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MemoryRouter, Route, Routes, useLocation } from 'react-router'
import { ApiError } from '@antresol/addon-sdk'
import type { OnlinePlayState } from '../OnlineSheet'

// the core's heartbeat and HLS stop: an online stream must not touch them
vi.mock('@antresol/test-core/api/client', async (orig) => ({
  ...(await orig<typeof import('@antresol/test-core/api/client')>()),
  touchHls: vi.fn(() => new Promise(() => {})),
  stopHls: vi.fn(() => Promise.resolve()),
}))
vi.mock('../api', async (orig) => ({
  ...(await orig<typeof import('../api')>()),
  onlinePlay: vi.fn(),
  onlineStop: vi.fn(() => Promise.resolve()),
  onlineProgress: vi.fn(),
  onlineSources: vi.fn(),
  onlineBrowse: vi.fn(),
  restoreOwn: vi.fn(),
  saveOnlineProgress: vi.fn(() => Promise.resolve()),
}))
vi.mock('hls.js', () => {
  class FakeHls {
    static Events = { ERROR: 'error' }
    static ErrorTypes = { NETWORK_ERROR: 'networkError' }
    static isSupported = () => true
    on() {}
    loadSource() {}
    attachMedia() {}
    destroy() {}
  }
  return { default: FakeHls }
})

import { resetAudioForTests } from '@antresol/test-core/player/audio/engine'
import { session } from '@antresol/test-core/state/session'
import { onlineBrowse, onlinePlay, onlineProgress, onlineSources, restoreOwn } from '../api'
import { OnlinePlayer } from '../OnlinePlayer'
import { OnlineSheet } from '../OnlineSheet'
import { translate } from '../i18n'
import type { OnlineEntry, OnlineProgress } from '../types'

const json = (v: unknown, status = 200) => new Response(JSON.stringify(v), { status, headers: { 'Content-Type': 'application/json' } })

// ---------- «Продолжить на TV» in the online player ----------

const PLAY = '/addons/online/play/:kind/:tmdbId'
const MEDIA = '/api/addons/online/x/media/'
const TV = {
  deviceKey: 'k-living',
  name: 'Гостиная',
  model: 'Android TV',
  platform: 'androidtv',
  profile: { id: 2, name: 'Anna', avatar: 'grad-1' },
  lastSeen: '2026-12-06T10:00:00Z',
  lastUsed: null,
}
const episodes = [1, 2, 3].map((e) => ({ season: 2, episode: e, name: `Серия ${e}`, ref: `ep-2-${e}` }))
const series: OnlinePlayState = {
  ref: 'ep-2-2',
  quality: '720p',
  title: 'Сериал',
  subtitle: 'Сезон 2, серия 2',
  poster: '/api/images/abc123.jpg',
  season: 2,
  episode: 2,
  source: 'alpha',
  voice: 'Дубляж',
  episodes,
}
const movie: OnlinePlayState = { ref: 'file-1', quality: '1080p', title: 'Фильм', season: 0, episode: 0, source: 'alpha', voice: 'Дубляж', episodes: [] }

let sends: Record<string, unknown>[] = []
let targetCalls = 0
/** The TVs the server lists (GET /api/sendto/targets). */
let tvs: unknown[] = [TV]

/** What a play answer holds; `sendRef` is the server's play ref of what plays. */
const answer = (n: number, body: { ref: string; startSec?: number }, sendRef?: string) => ({
  mode: 'stream' as const,
  kind: 'mp4' as const,
  url: `${MEDIA}sid${n}/${body.ref}`,
  session: `sid${n}`,
  startSec: body.startSec ?? 0,
  audio: [],
  audioIndex: -1,
  subtitles: [],
  quality: { options: ['1080p', '720p'], current: '720p' },
  ...(sendRef ? { sendRef } : {}),
})

beforeEach(() => {
  resetAudioForTests()
  sends = []
  targetCalls = 0
  tvs = [TV]
  vi.spyOn(HTMLMediaElement.prototype, 'play').mockImplementation(() => Promise.resolve())
  vi.spyOn(HTMLMediaElement.prototype, 'pause').mockImplementation(() => {})
  vi.spyOn(HTMLMediaElement.prototype, 'load').mockImplementation(() => {})
  vi.stubGlobal(
    'fetch',
    vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input)
      if (url.endsWith('/api/sendto/targets')) {
        targetCalls++
        return json({ targets: tvs })
      }
      if (url.endsWith('/api/sendto') && init?.method === 'POST') {
        sends.push(JSON.parse(String(init.body)) as Record<string, unknown>)
        return json({ id: 1, deviceName: 'Гостиная', expiresAt: '2026-12-06T10:30:00Z' })
      }
      return json({})
    }),
  )
  vi.mocked(onlineProgress).mockResolvedValue({
    entries: [{ kind: 'series', tmdbId: 77, season: 2, episode: 2, positionMs: 30_000, durationMs: 600_000, finished: false, source: 'alpha', voice: 'Дубляж', quality: '720p', updatedAt: '' }],
    last: { source: 'alpha', voice: 'Дубляж', quality: '720p', season: 2, episode: 2 },
  })
})
afterEach(() => {
  vi.clearAllMocks()
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
  resetAudioForTests()
  session.reset()
  localStorage.clear()
})

function renderPlayer(state: OnlinePlayState, path = '/addons/online/play/series/77') {
  return render(
    <MemoryRouter initialEntries={[{ pathname: path, state }]}>
      <Routes>
        <Route path={PLAY} element={<OnlinePlayer />} />
        <Route path="/title/:kind/:tmdbId" element={<p>Страница</p>} />
      </Routes>
    </MemoryRouter>,
  )
}

async function loaded() {
  // the player's chunk loads on first use: slow on a busy machine
  const video = (await screen.findByTestId('player', {}, { timeout: 10_000 })).querySelector('video')!
  await waitFor(() => expect(video.getAttribute('src')).toMatch(/^\/api\/addons\/online\/x\/media\//))
  Object.defineProperty(video, 'duration', { configurable: true, value: 600 })
  act(() => {
    fireEvent.loadedMetadata(video)
  })
  return video
}

const SEND = { name: 'Продолжить на TV' }

describe('«Продолжить на TV» in the online player', () => {
  it('sends the episode, its title and the server’s play ref to the TV, from where it is', async () => {
    vi.mocked(onlinePlay).mockImplementation(async (body) => answer(1, body, 'ref-ep-2-2-720p'))
    renderPlayer(series)
    await loaded()
    await userEvent.click(await screen.findByRole('button', SEND))
    await waitFor(() => expect(sends).toHaveLength(1))
    expect(sends[0]).toEqual({
      deviceKey: 'k-living',
      online: {
        addon: 'online',
        way: 'online:way',
        kind: 'series',
        tmdbId: 77,
        season: 2,
        episode: 2,
        ref: 'ref-ep-2-2-720p',
        title: 'Сериал',
        poster: '/api/images/abc123.jpg',
      },
      positionMs: 30_000,
    })
    expect(await screen.findByText('Отправлено на Гостиная')).toBeInTheDocument()
  })

  it('a film is sent without a season or an episode', async () => {
    vi.mocked(onlineProgress).mockResolvedValue({ entries: [], last: null })
    vi.mocked(onlinePlay).mockImplementation(async (body) => answer(1, body, 'ref-film'))
    renderPlayer(movie, '/addons/online/play/movie/603')
    await loaded()
    await userEvent.click(await screen.findByRole('button', SEND))
    await waitFor(() => expect(sends).toHaveLength(1))
    expect(sends[0]).toEqual({
      deviceKey: 'k-living',
      online: { addon: 'online', way: 'online:way', kind: 'movie', tmdbId: 603, ref: 'ref-film', title: 'Фильм' },
      positionMs: 0,
    })
  })

  it('until the server gives a play ref there is no button, and the TVs are not even asked', async () => {
    vi.mocked(onlinePlay).mockImplementation(async (body) => answer(1, body))
    renderPlayer(series)
    await loaded()
    await act(async () => {})
    expect(screen.queryByRole('button', SEND)).not.toBeInTheDocument()
    expect(targetCalls).toBe(0)
  })

  it('a ref that arrives with a later play answer (another quality) is the one sent', async () => {
    let n = 0
    vi.mocked(onlinePlay).mockImplementation(async (body) => answer(++n, body, body.quality === '1080p' ? 'ref-1080' : 'ref-720'))
    renderPlayer(series)
    await loaded()
    await userEvent.click(await screen.findByRole('button', { name: /^Качество/ }))
    await userEvent.click(await screen.findByRole('menuitemradio', { name: /1080p/ }))
    await waitFor(() => expect(onlinePlay).toHaveBeenCalledWith(expect.objectContaining({ quality: '1080p' })))
    await userEvent.click(await screen.findByRole('button', SEND))
    await waitFor(() => expect(sends).toHaveLength(1))
    expect((sends[0]!.online as { ref: string }).ref).toBe('ref-1080')
  })
})

// ---------- the picker: «Моя отметка» ----------

const src = { id: 'alpha', name: 'Alpha', quality: '1080p', ref: 'src-alpha' }
const seasonOne = {
  level: 'episodes',
  season: 1,
  voices: [{ name: 'Дубляж', active: true, ref: 'v-dub' }],
  episodes: [1, 2, 3].map((e) => ({ season: 1, episode: e, name: `Серия ${e}`, ref: `ep-1-${e}`, qualities: ['1080p', '720p'], subtitles: 0 })),
}
const filmLevel = {
  level: 'movie',
  files: [{ name: 'Фильм', voice: 'Дубляж', qualities: ['1080p'], ref: 'file-1', subtitles: 0 }],
}
const entry = (over: Partial<OnlineEntry>): OnlineEntry => ({
  kind: 'series', tmdbId: 77, season: 1, episode: 3, positionMs: 65_000, durationMs: 600_000, finished: false,
  source: 'alpha', voice: 'Дубляж', quality: '1080p', updatedAt: '2026-12-06T10:00:00Z', ...over,
})
const own = (over: Partial<NonNullable<OnlineProgress['own']>> = {}) => ({
  season: 1, episode: 2, positionMs: 43_000, durationMs: 600_000, played: false, updatedAt: '2026-12-06T09:00:00Z', ...over,
})
/** Anna's place is the Family's: E3 at 1:05, her own mark is E2 at 0:43. */
const underFamily = (over: Partial<OnlineProgress> = {}): OnlineProgress => ({
  entries: [entry({ viaFamily: 'Семья' })],
  last: { source: 'alpha', voice: 'Дубляж', quality: '1080p', season: 1, episode: 3 },
  own: own(),
  viaFamily: 'Семья',
  ...over,
})

let seen: { pathname: string; search: string; state: unknown } | null = null
function Spy() {
  const l = useLocation()
  seen = { pathname: l.pathname, search: l.search, state: l.state }
  return null
}

function renderSheet(kind: 'movie' | 'series' = 'series', replace = false) {
  const onClose = vi.fn()
  render(
    <MemoryRouter initialEntries={['/title/x']}>
      <Routes>
        <Route
          path="*"
          element={
            <>
              <Spy />
              <OnlineSheet kind={kind} tmdbId={77} title="Дюна" poster="/api/images/p.jpg" replace={replace} onClose={onClose} />
            </>
          }
        />
      </Routes>
    </MemoryRouter>,
  )
  return onClose
}

const OWN_BUTTON = { name: 'Моя отметка · С1 Э2 0:43' }

/** A button of the sheet once it can be pressed (the sheet disables «Смотреть» while it browses). */
async function enabled(name: string | RegExp) {
  const b = await screen.findByRole('button', { name })
  await waitFor(() => expect(b).toBeEnabled())
  return b
}

describe('the picker under a Family', () => {
  beforeEach(() => {
    seen = null
    session.reset()
    vi.mocked(onlineSources).mockResolvedValue([src])
    vi.mocked(onlineBrowse).mockImplementation(async (ref) => (ref === 'src-alpha' ? seasonOne : ref === 'film' ? filmLevel : seasonOne) as never)
    vi.mocked(onlineProgress).mockResolvedValue(underFamily())
  })

  it('offers the Family’s place to continue from and a way back to its own mark', async () => {
    renderSheet()
    await enabled('Продолжить с 1:05 · Семья')
    expect(screen.getByRole('button', OWN_BUTTON)).toBeEnabled()
    // the plain «Смотреть» gave way to the Family’s
    expect(screen.queryByRole('button', { name: 'Смотреть' })).not.toBeInTheDocument()
  })

  it('«Продолжить с …» plays the Family’s place as before (the saved position)', async () => {
    renderSheet()
    await userEvent.click(await enabled('Продолжить с 1:05 · Семья'))
    await waitFor(() => expect(seen?.pathname).toBe('/addons/online/play/series/77'))
    expect(seen!.state).toMatchObject({ ref: 'ep-1-3', season: 1, episode: 3, startSec: 65 })
    expect(restoreOwn).not.toHaveBeenCalled()
  })

  it('«Моя отметка» restores it, then plays from 0:43 of its episode', async () => {
    vi.mocked(restoreOwn).mockResolvedValue(entry({ episode: 2, positionMs: 43_000 }))
    const onClose = renderSheet()
    await userEvent.click(await screen.findByRole('button', OWN_BUTTON))
    await waitFor(() => expect(seen?.pathname).toBe('/addons/online/play/series/77'))
    expect(restoreOwn).toHaveBeenCalledWith('series', 77)
    // the player looks the remembered choices up again, at the restored place
    expect(seen!.search).toBe('?s=1&e=2&t=43')
    expect(seen!.state).toMatchObject({ title: 'Дюна', poster: '/api/images/p.jpg' })
    expect(onClose).toHaveBeenCalled()
  })

  it('inside the player the way back replaces its history entry like «Смотреть» does', async () => {
    vi.mocked(restoreOwn).mockResolvedValue(entry({ episode: 2, positionMs: 43_000 }))
    renderSheet('series', true)
    await userEvent.click(await screen.findByRole('button', OWN_BUTTON))
    await waitFor(() => expect(seen?.search).toBe('?s=1&e=2&t=43'))
  })

  it('over the player «Смотреть» keeps its name (it goes on where the video is), the way back stays', async () => {
    renderSheet('series', true)
    await enabled('Смотреть')
    expect(screen.getByRole('button', OWN_BUTTON)).toBeEnabled()
    expect(screen.queryByRole('button', { name: /Продолжить с/ })).not.toBeInTheDocument()
  })

  it('a second tap while it is going back does nothing more', async () => {
    let release!: (e: OnlineEntry) => void
    vi.mocked(restoreOwn).mockImplementation(() => new Promise<OnlineEntry>((r) => (release = r)))
    renderSheet()
    const button = await screen.findByRole('button', OWN_BUTTON)
    await userEvent.click(button)
    await waitFor(() => expect(button).toBeDisabled())
    await userEvent.click(button)
    expect(restoreOwn).toHaveBeenCalledTimes(1)
    await act(async () => release(entry({ episode: 2, positionMs: 43_000 })))
    await waitFor(() => expect(seen?.search).toBe('?s=1&e=2&t=43'))
  })

  it('a film’s mark is just the time, and the film plays from it', async () => {
    vi.mocked(onlineSources).mockResolvedValue([{ ...src, ref: 'film' }])
    vi.mocked(onlineProgress).mockResolvedValue(
      underFamily({ entries: [entry({ kind: 'movie', season: 0, episode: 0, positionMs: 65_000, viaFamily: 'Семья' })], own: own({ season: 0, episode: 0 }) }),
    )
    vi.mocked(restoreOwn).mockResolvedValue(entry({ kind: 'movie', season: 0, episode: 0, positionMs: 43_000 }))
    renderSheet('movie')
    await userEvent.click(await screen.findByRole('button', { name: 'Моя отметка · 0:43' }))
    await waitFor(() => expect(restoreOwn).toHaveBeenCalledWith('movie', 77))
    await waitFor(() => expect(seen?.search).toBe('?s=0&e=0&t=43'))
  })

  it('a mark that was watched to the end reads «просмотрено» and goes back to the picker, now on the place after it', async () => {
    vi.mocked(onlineProgress)
      .mockResolvedValueOnce(underFamily({ own: own({ played: true, positionMs: 0 }) }))
      .mockResolvedValue({ entries: [entry({ episode: 2, positionMs: 600_000, finished: true })], last: { source: 'alpha', voice: 'Дубляж', quality: '1080p', season: 1, episode: 2 }, own: null, viaFamily: null })
    vi.mocked(restoreOwn).mockResolvedValue(entry({ episode: 2, positionMs: 600_000, finished: true }))
    // the second search takes a moment, as the real one does (about 10 s): the picker shows it while it waits
    vi.mocked(onlineSources)
      .mockResolvedValueOnce([src])
      .mockImplementation(() => new Promise((r) => setTimeout(() => r([src]), 30)))
    renderSheet()
    await userEvent.click(await screen.findByRole('button', { name: 'Моя отметка · С1 Э2 просмотрено' }))
    await waitFor(() => expect(onlineProgress).toHaveBeenCalledTimes(2))
    // the sheet read its place again: the own mark is spent, the finished E2 offers E3
    await waitFor(() => expect(screen.queryByRole('button', { name: /Моя отметка/ })).not.toBeInTheDocument())
    expect(await screen.findByRole('radio', { name: /Серия 3/ })).toHaveAttribute('aria-checked', 'true')
    expect(seen?.pathname).toBe('/title/x')
  })

  it('«Своего места здесь нет» (409): it says so, the button goes, the picker stays and «Продолжить» still plays', async () => {
    vi.mocked(restoreOwn).mockRejectedValue(new ApiError(409, 'Своего места здесь нет'))
    renderSheet()
    await userEvent.click(await screen.findByRole('button', OWN_BUTTON))
    expect(await screen.findByRole('alert')).toHaveTextContent('Своего места здесь нет')
    expect(screen.queryByRole('button', { name: /Моя отметка/ })).not.toBeInTheDocument()
    expect(seen?.pathname).toBe('/title/x')
    await userEvent.click(await enabled('Продолжить с 1:05 · Семья'))
    await waitFor(() => expect(seen?.pathname).toBe('/addons/online/play/series/77'))
  })

  it('the failure is gone when another episode is chosen', async () => {
    vi.mocked(restoreOwn).mockRejectedValue(new ApiError(503, 'Сервер недоступен'))
    renderSheet()
    await userEvent.click(await screen.findByRole('button', OWN_BUTTON))
    expect(await screen.findByRole('alert')).toHaveTextContent('Сервер недоступен')
    await userEvent.click(screen.getByRole('radio', { name: /Серия 1/ }))
    await waitFor(() => expect(screen.queryByRole('alert')).not.toBeInTheDocument())
  })

  it('another failure says why and leaves the button to try again', async () => {
    vi.mocked(restoreOwn).mockRejectedValueOnce(new ApiError(503, 'Сервер недоступен')).mockResolvedValue(entry({ episode: 2, positionMs: 43_000 }))
    renderSheet()
    await userEvent.click(await screen.findByRole('button', OWN_BUTTON))
    expect(await screen.findByRole('alert')).toHaveTextContent('Сервер недоступен')
    const again = screen.getByRole('button', OWN_BUTTON)
    expect(again).toBeEnabled()
    await userEvent.click(again)
    await waitFor(() => expect(seen?.search).toBe('?s=1&e=2&t=43'))
    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
  })

  it('a profile that is not under a Family sees the plain «Смотреть» and no way back', async () => {
    vi.mocked(onlineProgress).mockResolvedValue({
      entries: [entry({ positionMs: 65_000 })],
      last: { source: 'alpha', voice: 'Дубляж', quality: '1080p', season: 1, episode: 3 },
      own: null,
      viaFamily: null,
    })
    renderSheet()
    await enabled('Смотреть')
    expect(screen.queryByRole('button', { name: /Моя отметка/ })).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /Продолжить с/ })).not.toBeInTheDocument()
  })

  it('an addon server that has no own mark yet (the keys are absent) shows the plain picker', async () => {
    vi.mocked(onlineProgress).mockResolvedValue({ entries: [entry({})], last: { source: 'alpha', voice: 'Дубляж', quality: '1080p', season: 1, episode: 3 } })
    renderSheet()
    await enabled('Смотреть')
    expect(screen.queryByRole('button', { name: /Моя отметка/ })).not.toBeInTheDocument()
  })

  it('«Продолжить с …» names the Family only for the place that is its: another episode is plain «Смотреть»', async () => {
    renderSheet()
    await enabled('Продолжить с 1:05 · Семья')
    await userEvent.click(screen.getByRole('radio', { name: /Серия 1/ }))
    await enabled('Смотреть')
    expect(screen.getByRole('button', OWN_BUTTON)).toBeEnabled()
  })

  it('no source, no way back: a failed search shows the problem only', async () => {
    vi.mocked(onlineSources).mockResolvedValue([])
    renderSheet()
    expect(await screen.findByRole('alert')).toHaveTextContent('Онлайн-источники ничего не нашли')
    expect(screen.queryByRole('button', { name: /Моя отметка/ })).not.toBeInTheDocument()
  })
})

describe('the strings', () => {
  it('have both languages, neutral', () => {
    expect(translate('ru', 'online.backToOwn', { place: 'С1 Э2 0:43' })).toBe('Моя отметка · С1 Э2 0:43')
    expect(translate('en', 'online.backToOwn', { place: 'S1, E2 0:43' })).toBe('My mark · S1, E2 0:43')
    expect(translate('ru', 'online.resumeFamily', { time: '1:05', family: 'Семья' })).toBe('Продолжить с 1:05 · Семья')
    expect(translate('en', 'online.resumeFamily', { time: '1:05', family: 'Family' })).toBe('Resume from 1:05 · Family')
    expect(translate('ru', 'online.ownWatched')).toBe('просмотрено')
    expect(translate('en', 'online.ownWatched')).toBe('watched')
  })
})
