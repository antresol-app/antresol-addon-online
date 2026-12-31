// A «Продолжить» card (no router state: the remembered source is looked up
// again). The app chose that source, not the viewer: when it does not play,
// another one in the same voice-over takes its place, as for a tap on an
// episode.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MemoryRouter, Route, Routes } from 'react-router'
import { ApiError } from '@antresol/addon-sdk'
import type { OnlinePlayState } from '../OnlineSheet'
import type { OnlineLevel, OnlinePlayRequest, OnlinePlayResponse } from '../types'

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
  onlineSource: vi.fn(),
  onlineSources: vi.fn(),
  onlineBrowse: vi.fn(),
  onlineHabit: vi.fn(() => Promise.resolve('')),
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
import { onlineBrowse, onlinePlay, onlineProgress, onlineSource, onlineSources, saveOnlineProgress } from '../api'
import { OnlinePlayer } from '../OnlinePlayer'

const MEDIA = '/api/addons/online/x/media/'
const CARD = '/addons/online/play/series/77?s=2&e=2&t=90'
const DUB = 'Дубляж'
const FAILED = 'Источник не ответил'

/** A season of one source in the active voice `active`; its refs are `<id>-<episode>`. */
const season = (id: string, active: string, episodes = [1, 2, 3], voices = [active]): OnlineLevel => ({
  level: 'episodes',
  season: 2,
  voices: voices.map((name) => ({ name, active: name === active, ref: `${id}:${name}` })),
  episodes: episodes.map((n) => ({ season: 2, episode: n, name: `Серия ${n}`, qualities: ['1080p', '720p'], ref: `${id}-${n}`, subtitles: 0 })),
})

const source = (id: string, quality = '', refused = false) => ({ id, name: id, quality, ref: `${id}:src`, ...(refused ? { refused } : {}) })

let levels: Record<string, OnlineLevel | number>
let n = 0

const answer = (body: OnlinePlayRequest, ref = body.ref): OnlinePlayResponse => {
  n++
  return {
    mode: 'stream', kind: 'mp4', url: `${MEDIA}sid${n}/${ref}`, session: `sid${n}`, startSec: body.startSec ?? 0,
    audio: [], audioIndex: -1, subtitles: [], quality: { options: ['1080p', '720p'], current: body.quality || '1080p' },
    ...(ref !== body.ref ? { played: ref } : {}),
  }
}

/** The server: the refs of `down` do not play; of an auto play, the first of its refs that does. */
function server(down: string[], prefer?: string) {
  vi.mocked(onlinePlay).mockImplementation(async (body) => {
    const refs = [body.ref, ...(body.auto ? (body.next ?? []) : [])]
    const ref = prefer && refs.includes(prefer) ? prefer : refs.find((r) => !down.includes(r))
    if (!ref || down.includes(ref)) throw new ApiError(502, FAILED)
    return answer(body, ref)
  })
}

const asked = () => vi.mocked(onlinePlay).mock.calls.map(([b]) => ({ ref: b.ref, auto: b.auto, next: b.next, startSec: b.startSec }))

beforeEach(() => {
  n = 0
  resetAudioForTests()
  vi.spyOn(HTMLMediaElement.prototype, 'play').mockImplementation(() => Promise.resolve())
  vi.spyOn(HTMLMediaElement.prototype, 'pause').mockImplementation(() => {})
  vi.spyOn(HTMLMediaElement.prototype, 'load').mockImplementation(() => {})
  levels = {
    'alpha:src': season('alpha', DUB),
    'beta:src': season('beta', DUB),
    'gamma:src': season('gamma', 'LostFilm', [1, 2, 3], ['LostFilm', DUB]),
    [`gamma:${DUB}`]: season('gamma', DUB, [1, 2, 3], ['LostFilm', DUB]),
  }
  server([])
  vi.mocked(onlineProgress).mockResolvedValue({
    entries: [{ kind: 'series', tmdbId: 77, season: 2, episode: 2, positionMs: 90_000, durationMs: 600_000, finished: false, source: 'alpha', voice: DUB, quality: '720p', updatedAt: '' }],
    last: { source: 'alpha', voice: DUB, quality: '720p', season: 2, episode: 2 },
  })
  vi.mocked(onlineSource).mockImplementation(async (_k, _t, id) => source(id))
  vi.mocked(onlineSources).mockResolvedValue([source('alpha'), source('gamma', '720p'), source('beta', '1080p')])
  vi.mocked(onlineBrowse).mockImplementation(async (ref) => {
    const lv = levels[ref]
    if (typeof lv === 'number' || !lv) throw new ApiError(typeof lv === 'number' ? lv : 502, FAILED)
    return lv
  })
})
afterEach(() => {
  vi.clearAllMocks()
  resetAudioForTests()
  session.reset()
  localStorage.clear()
})

const renderAt = (entry: string | { pathname: string; state: OnlinePlayState }) =>
  render(
    <MemoryRouter initialEntries={[entry]}>
      <Routes>
        <Route path="/addons/online/play/:kind/:tmdbId" element={<OnlinePlayer />} />
        <Route path="/title/:kind/:tmdbId" element={<p>Страница</p>} />
      </Routes>
    </MemoryRouter>,
  )

/** The element got its metadata: the stream of `ref` plays. */
async function playing(ref: string) {
  const video = (await screen.findByTestId('player', {}, { timeout: 10_000 })).querySelector('video')!
  await waitFor(() => expect(video.getAttribute('src')).toMatch(new RegExp(`^${MEDIA}sid\\d+/${ref}$`)))
  Object.defineProperty(video, 'duration', { configurable: true, value: 600 })
  act(() => {
    fireEvent.loadedMetadata(video)
  })
  return video
}

const saved = async () => {
  await userEvent.click(screen.getByRole('button', { name: 'Закрыть плеер' }))
  await waitFor(() => expect(saveOnlineProgress).toHaveBeenCalled())
  return vi.mocked(saveOnlineProgress).mock.calls.map((c) => c[0])
}

describe('OnlinePlayer from a «Продолжить» card', () => {
  it('a remembered source that plays is asked alone: no list, no other source', async () => {
    renderAt(CARD)
    await playing('alpha-2')
    expect(asked()).toEqual([{ ref: 'alpha-2', auto: true, next: undefined, startSec: 90 }])
    expect(onlineSources).not.toHaveBeenCalled()
  })

  it('one that does not play gives way to the others in that voice, at the same place; the progress is of the one that plays', async () => {
    server(['alpha-2'])
    renderAt(CARD)
    await playing('beta-2')
    // the better picture first; all of them for the server to choose among
    expect(asked()).toEqual([
      { ref: 'alpha-2', auto: true, next: undefined, startSec: 90 },
      { ref: 'beta-2', auto: true, next: ['gamma-2'], startSec: 90 },
    ])
    expect(screen.queryByText(FAILED)).toBeNull()
    const saves = await saved()
    expect(saves.map((s) => s.source)).toEqual(saves.map(() => 'beta'))
    expect(saves.at(-1)).toMatchObject({ season: 2, episode: 2, positionMs: 90_000, source: 'beta', voice: DUB, quality: '720p', nextSeason: 2, nextEpisode: 3 })
    expect(saves.at(-1)).not.toHaveProperty('byHand')
  })

  it('the server’s `played` names the one the progress is of', async () => {
    server(['alpha-2'], 'gamma-2')
    renderAt(CARD)
    await playing('gamma-2')
    expect((await saved()).at(-1)).toMatchObject({ source: 'gamma', voice: DUB, voices: ['LostFilm', DUB] })
  })

  it('«Следующая серия» and another quality go on with the source that took over', async () => {
    server(['alpha-2', 'alpha-3'])
    renderAt(CARD)
    const video = await playing('beta-2')
    Object.defineProperty(video, 'currentTime', { configurable: true, writable: true, value: 599.5 })
    act(() => {
      fireEvent.ended(video)
    })
    await playing('beta-3')
    expect(vi.mocked(onlinePlay).mock.calls.at(-1)![0]).toMatchObject({ ref: 'beta-3', quality: '720p' })
    expect(saveOnlineProgress).toHaveBeenCalledWith(expect.objectContaining({ episode: 2, source: 'beta', positionMs: 600_000 }), false)
  })

  it('a source whose listing fails gives way too', async () => {
    levels['alpha:src'] = 502
    renderAt(CARD)
    await playing('beta-2')
    expect(asked()).toEqual([{ ref: 'beta-2', auto: true, next: ['gamma-2'], startSec: 90 }])
    expect((await saved()).at(-1)).toMatchObject({ source: 'beta', voice: DUB })
  })

  it('a film too', async () => {
    const film = (id: string): OnlineLevel => ({ level: 'movie', files: [{ name: DUB, voice: DUB, qualities: ['720p'], ref: `${id}-film`, subtitles: 0 }] })
    levels = { 'alpha:src': film('alpha'), 'beta:src': film('beta'), 'gamma:src': 502 }
    server(['alpha-film'])
    vi.mocked(onlineProgress).mockResolvedValue({ entries: [], last: { source: 'alpha', voice: DUB, quality: '', season: 0, episode: 0 } })
    renderAt('/addons/online/play/movie/77?t=90')
    await playing('beta-film')
    expect((await saved()).at(-1)).toMatchObject({ kind: 'movie', source: 'beta', voice: DUB, season: 0, episode: 0 })
  })

  it('takes no source that was refused lately, has another voice or lacks the episode: the failure is shown', async () => {
    server(['alpha-2'])
    vi.mocked(onlineSources).mockResolvedValue([source('alpha'), source('beta', '', true), source('gamma'), source('delta')])
    levels['gamma:src'] = season('gamma', 'LostFilm')
    levels['delta:src'] = season('delta', DUB, [1])
    renderAt(CARD)
    expect(await screen.findByText(FAILED, {}, { timeout: 10_000 })).toBeInTheDocument()
    expect(asked()).toEqual([{ ref: 'alpha-2', auto: true, next: undefined, startSec: 90 }])
    expect(onlineBrowse).not.toHaveBeenCalledWith('beta:src', undefined)
  })

  it('goes on until one plays, and asks for the list once', async () => {
    for (const id of ['delta', 'epsilon', 'zeta', 'eta']) levels[`${id}:src`] = season(id, DUB)
    vi.mocked(onlineSources).mockResolvedValue(['alpha', 'beta', 'delta', 'epsilon', 'zeta', 'eta'].map((id) => source(id, '1080p')))
    server(['alpha-2', 'beta-2', 'delta-2', 'epsilon-2', 'zeta-2'])
    renderAt(CARD)
    await playing('eta-2')
    expect(asked().map((a) => [a.ref, a.next])).toEqual([['alpha-2', undefined], ['beta-2', ['delta-2']], ['epsilon-2', ['zeta-2']], ['eta-2', undefined]])
    expect(onlineSources).toHaveBeenCalledTimes(1)
    expect((await saved()).every((s) => s.source === 'eta' && s.positionMs === 90_000)).toBe(true)
  })

  it('goes on too when the remembered source could not be browsed', async () => {
    levels['alpha:src'] = 502
    for (const id of ['delta', 'epsilon']) levels[`${id}:src`] = season(id, DUB)
    vi.mocked(onlineSources).mockResolvedValue(['alpha', 'beta', 'delta', 'epsilon'].map((id) => source(id, '1080p')))
    server(['beta-2', 'delta-2'])
    renderAt(CARD)
    await playing('epsilon-2')
    expect(asked().map((a) => [a.ref, a.next])).toEqual([['beta-2', ['delta-2']], ['epsilon-2', undefined]])
  })

  it('a failure that is not the source’s asks no other one', async () => {
    vi.mocked(onlinePlay).mockRejectedValue(new ApiError(429, 'Занято'))
    renderAt(CARD)
    expect(await screen.findByText('Занято', {}, { timeout: 10_000 })).toBeInTheDocument()
    expect(onlineSources).not.toHaveBeenCalled()
  })

  it('a source picked by hand is not replaced', async () => {
    server(['alpha-2'])
    const picked: OnlinePlayState = { ref: 'alpha-2', quality: '', title: 'Сериал', season: 2, episode: 2, source: 'alpha', voice: DUB, episodes: [], startSec: 90, picked: true }
    renderAt({ pathname: '/addons/online/play/series/77', state: picked })
    expect(await screen.findByText(FAILED, {}, { timeout: 10_000 })).toBeInTheDocument()
    expect(asked()).toEqual([{ ref: 'alpha-2', auto: undefined, next: undefined, startSec: 90 }])
    expect(onlineSources).not.toHaveBeenCalled()
  })
})
