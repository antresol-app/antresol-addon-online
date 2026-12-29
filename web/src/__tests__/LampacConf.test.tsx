// «Аккаунты и прокси Lampac»: the rows, the sheets, what is sent, and a
// server without the folder shared with Lampac.
import { afterEach, describe, expect, it, vi } from 'vitest'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MemoryRouter } from 'react-router'
import { LampacConf } from '../pages/LampacConf'
import type { LampacConf as Conf } from '../types'

const X = '/api/addons/online/x/admin/lampac/conf'
const json = (b: unknown, status = 200) => new Response(JSON.stringify(b), { status, headers: { 'Content-Type': 'application/json' } })
const NONE: Conf['proxy'] = { url: '', username: '', passwordSet: false, manual: false }
const conf = (over: Partial<Conf> = {}): Conf => ({ state: 'ok', sources: [{ name: 'Alpha', kind: 'login', login: 'me', secretSet: true, proxy: true }], proxy: NONE, ...over })

function serve(first: Conf, change: () => Response = () => json(first)) {
  const calls: { url: string; method: string; body: unknown }[] = []
  vi.stubGlobal(
    'fetch',
    vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const method = init?.method ?? 'GET'
      if (method === 'GET') return json(first)
      calls.push({ url: String(input), method, body: typeof init?.body === 'string' ? JSON.parse(init.body) : undefined })
      return change()
    }),
  )
  const onSaved = vi.fn()
  render(
    <MemoryRouter>
      <LampacConf onSaved={onSaved} />
    </MemoryRouter>,
  )
  return { calls, onSaved }
}
afterEach(() => vi.unstubAllGlobals())

describe('Lampac’s own settings', () => {
  it.each([
    ['none', 'Нет общей папки с Lampac'],
    ['readonly', 'Нет прав на запись в init.conf'],
    ['invalid', 'В init.conf ошибка: исправьте её в файле'],
  ] as const)('says why they are unavailable: %s', async (state, why) => {
    serve(conf({ state, sources: [] }))
    expect(await screen.findByText(why)).toBeInTheDocument()
    expect(screen.queryByText('Добавить источник…')).toBeNull()
    expect(screen.getByRole('link', { name: 'Как включить' })).toBeInTheDocument()
  })

  it('a saved password is said to be saved, and stays when none is typed', async () => {
    const { calls, onSaved } = serve(conf())
    await userEvent.click(await screen.findByText('Alpha'))
    const sheet = await screen.findByRole('dialog')
    const password = within(sheet).getByLabelText('Пароль')
    expect(password).toHaveValue('')
    expect(password).toHaveAttribute('placeholder', 'Сохранено — введите, чтобы заменить')
    await userEvent.click(within(sheet).getByRole('switch', { name: 'Через прокси' }))
    await userEvent.click(within(sheet).getByRole('button', { name: 'Сохранить' }))
    await waitFor(() => expect(onSaved).toHaveBeenCalledOnce())
    expect(calls).toEqual([{ url: `${X}/source`, method: 'PUT', body: { name: 'Alpha', kind: 'login', login: 'me', proxy: false } }])
    expect(screen.queryByRole('dialog')).toBeNull()
  })

  it('adds a source, with nothing to save until it has a sign-in', async () => {
    const { calls } = serve(conf({ sources: [] }))
    await userEvent.click(await screen.findByText('Добавить источник…'))
    const sheet = await screen.findByRole('dialog')
    const save = within(sheet).getByRole('button', { name: 'Сохранить' })
    await userEvent.type(within(sheet).getByLabelText('Источник'), 'Beta')
    await userEvent.type(within(sheet).getByLabelText('Логин'), 'me')
    expect(save).toBeDisabled()
    await userEvent.type(within(sheet).getByLabelText('Пароль'), 'pw{Enter}')
    await waitFor(() => expect(calls).toEqual([{ url: `${X}/source`, method: 'PUT', body: { name: 'Beta', kind: 'login', login: 'me', secret: 'pw', proxy: false } }]))
  })

  it('says that Lampac does not list a new source, until the next change', async () => {
    let unlisted = true
    serve(conf(), () => json(conf({ unlisted })))
    const add = async () => {
      await userEvent.click(await screen.findByText('Добавить источник…'))
      const sheet = await screen.findByRole('dialog')
      await userEvent.type(within(sheet).getByLabelText('Источник'), 'beta')
      await userEvent.type(within(sheet).getByLabelText('Логин'), 'me')
      await userEvent.type(within(sheet).getByLabelText('Пароль'), 'pw{Enter}')
      await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    }
    await add()
    expect(screen.getByRole('status')).toHaveTextContent('Lampac пока не показывает источник «beta»')
    unlisted = false
    await add()
    expect(screen.getByRole('status')).toBeEmptyDOMElement()
  })

  it('removes a source', async () => {
    const { calls } = serve(conf(), () => json(conf({ sources: [] })))
    await userEvent.click(await screen.findByText('Alpha'))
    await userEvent.click(within(await screen.findByRole('dialog')).getByRole('button', { name: 'Удалить' }))
    await waitFor(() => expect(screen.queryByText('Alpha')).toBeNull())
    expect(calls[0]).toMatchObject({ url: `${X}/source/Alpha`, method: 'DELETE' })
  })

  it('a refused proxy says why in the sheet, which stays open', async () => {
    const { calls } = serve(conf(), () => json({ error: 'Укажите адрес прокси' }, 422))
    await userEvent.click(await screen.findByText('Прокси'))
    const sheet = await screen.findByRole('dialog')
    await userEvent.type(within(sheet).getByLabelText('Адрес'), 'nonsense')
    await userEvent.click(within(sheet).getByRole('button', { name: 'Сохранить' }))
    expect(await within(sheet).findByRole('alert')).toHaveTextContent('Укажите адрес прокси')
    expect(calls[0]).toMatchObject({ url: `${X}/proxy`, body: { url: 'nonsense', username: '' } })
  })

  it('a list of proxies in the file is left to the file', async () => {
    serve(conf({ proxy: { ...NONE, manual: true } }))
    expect(await screen.findByText('Задан списком в init.conf')).toBeInTheDocument()
  })
})
