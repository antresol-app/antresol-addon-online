// An offer of the app's title page: its play ref read back, the stream opened
// before the player, the episodes of «Следующая серия», and a failure told to
// the app.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { render, waitFor } from '@testing-library/react'
import { MemoryRouter, Route, Routes, useLocation } from 'react-router'
import type { ItemDetail } from '@antresol/addon-sdk'
import { readRef, takeOpened, type WayOffer } from '../offer'
import { runWay } from '../ways'

const json = (b: unknown, status = 200) => new Response(JSON.stringify(b), { status, headers: { 'Content-Type': 'application/json' } })
const b64 = (v: unknown) => Buffer.from(JSON.stringify(v)).toString('base64url')
/** A ref as the server signs it: the file's path and title, then the quality the play asks. */
const playRef = (c: object, q = '1080p') => b64({ k: 'p', r: `${b64({ p: '/lite/x', c })}.sig`, q })

let calls: { path: string; body: any }[] = []
let playStatus = 200
const answer = { mode: 'online', url: '/u', session: 's1', startSec: 65, subtitles: [], quality: { options: [], current: '1080p' } }

function serve() {
  vi.stubGlobal(
    'fetch',
    vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const path = String(input).replace('/api/addons/online/x/', '')
      calls.push({ path, body: init?.body ? JSON.parse(String(init.body)) : undefined })
      if (path === 'play') return playStatus === 200 ? json(answer) : json({ error: 'нет' }, playStatus)
      if (path.startsWith('progress?')) return json({ entries: [{ season: 2, episode: 3, positionMs: 65000, finished: false }], last: null })
      if (path.startsWith('source?')) return json({ source: { id: 'alpha', name: 'A', quality: '', ref: 'src' } })
      if (path === 'browse?ref=src')
        return json({ level: 'episodes', voices: [{ name: 'Дубляж', active: true, ref: 'v' }], episodes: [3, 4].map((e) => ({ season: 2, episode: e, name: `Серия ${e}`, ref: `ep${e}`, qualities: [], subtitles: 0 })) })
      return json({})
    }),
  )
}

let where = ''
let state: any
function Probe() {
  const l = useLocation()
  where = l.pathname
  state = l.state
  return null
}

const item = { id: 0, kind: 'series', tmdbId: 77, title: 'Сёгун', poster: '' } as unknown as ItemDetail
const offer = (ref: string): WayOffer => ({ way: 'watch', ref, season: 2, episode: 3, caps: { videoCodecs: ['h264'], audioCodecs: ['aac'], containers: [] }, fail: vi.fn() })
const start = (o: WayOffer, close = vi.fn()) => {
  render(
    <MemoryRouter initialEntries={['/title/series/77']}>
      <Routes>
        <Route path="/title/:kind/:id" element={runWay(item, close, o)!} />
        <Route path="*" element={null} />
      </Routes>
      <Probe />
    </MemoryRouter>,
  )
  return close
}

beforeEach(() => {
  calls = []
  playStatus = 200
  localStorage.clear()
  serve()
})
afterEach(() => vi.unstubAllGlobals())

describe('an offer of the app', () => {
  it('reads a play ref back, its words in any alphabet', () => {
    expect(readRef(playRef({ k: 'series', t: 77, s: 2, e: 3, src: 'alpha', v: 'Дубляж' }))).toMatchObject({
      quality: '1080p', tmdbId: 77, season: 2, episode: 3, source: 'alpha', voice: 'Дубляж',
    })
    expect(readRef('nonsense')).toBeNull()
    expect(readRef(b64({ k: 'b', r: 'x.y' }))).toBeNull()
  })

  it('opens the stream at the saved place and hands the player what it plays', async () => {
    const o = offer(playRef({ k: 'series', t: 77, s: 2, e: 3, src: 'alpha', v: 'Дубляж' }))
    const close = start(o)
    await waitFor(() => expect(where).toBe('/addons/online/play/series/77'))
    expect(close).toHaveBeenCalled()
    expect(calls.filter((c) => c.path === 'play').map((c) => c.body)).toEqual([expect.objectContaining({ quality: '1080p', startSec: 65 })])
    expect(state).toMatchObject({
      quality: '1080p', title: 'Сёгун', season: 2, episode: 3, source: 'alpha', voice: 'Дубляж', startSec: 65,
      episodes: [{ season: 2, episode: 3, ref: 'ep3' }, { season: 2, episode: 4, ref: 'ep4' }],
    })
    // the player takes the opened stream once
    expect(takeOpened(state.ref, '1080p')).toEqual(answer)
    expect(takeOpened(state.ref, '1080p')).toBeNull()
    expect(o.fail).not.toHaveBeenCalled()
  })

  it('tells the app when the stream does not start, and stays', async () => {
    playStatus = 502
    const o = offer(playRef({ k: 'series', t: 77, s: 2, e: 3, src: 'alpha' }))
    const close = start(o)
    await waitFor(() => expect(o.fail).toHaveBeenCalled())
    expect(where).toBe('/title/series/77')
    expect(close).not.toHaveBeenCalled()
  })

  it('a ref of another title is refused without asking', async () => {
    const o = offer(playRef({ k: 'series', t: 5, s: 2, e: 3 }))
    start(o)
    await waitFor(() => expect(o.fail).toHaveBeenCalled())
    expect(calls.filter((c) => c.path === 'play')).toEqual([])
  })
})
