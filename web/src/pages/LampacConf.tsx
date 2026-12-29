// «Онлайн» → «Настройки» (admins): Lampac's own settings, kept in its
// init.conf: the accounts of its sources, which sources go through the proxy,
// and that proxy. They need the folder compose.yml shares between the server
// and Lampac; without it one row says so. A saved password or token is never
// read back: its field says it is saved, and a new one replaces it.
import { ApiError, ui } from '@antresol/addon-sdk'
import { useEffect, useState, type ReactNode } from 'react'
import { lampacConf, removeLampacConfSource, saveLampacConfProxy, saveLampacConfSource } from '../api'
import { useT, type TFunction } from '../i18n'
import type { LampacConf as Conf, LampacConfSource, LampacSignIn } from '../types'
import { lampacDocs } from './Settings'
import m from './Manage.module.css'

const { GroupedSection, ListLinkRow, ListRow, Select, Sheet, TextField, Toggle } = ui

const errorText = (e: unknown, fallback: string) => (e instanceof ApiError ? e.message : fallback)

/** The row's dimmed end: how the source signs in, and the proxy. */
const sourceValue = (s: LampacConfSource, t: TFunction): string =>
  [s.kind === 'login' ? t('conf.login') : s.kind === 'token' ? t('conf.token') : '', s.proxy ? t('conf.proxy') : ''].filter(Boolean).join(' · ')

const NEW: LampacConfSource = { name: '', kind: 'login', login: '', secretSet: false, proxy: false }

/** `onSaved`: Lampac has a changed file (it applies it within a second or so). */
export function LampacConf({ onSaved }: { onSaved?: () => void }) {
  const t = useT()
  const [conf, setConf] = useState<Conf | null>(null)
  const [source, setSource] = useState<LampacConfSource | null>(null)
  const [proxy, setProxy] = useState(false)
  // the name just saved that Lampac does not list
  const [unlisted, setUnlisted] = useState('')
  useEffect(() => {
    const ac = new AbortController()
    lampacConf(ac.signal).then(setConf, () => {})
    return () => ac.abort()
  }, [])
  if (!conf?.state) return null

  if (conf.state !== 'ok') {
    const why = conf.state === 'none' ? t('conf.none') : conf.state === 'readonly' ? t('conf.readonly') : t('conf.invalid')
    return (
      <GroupedSection
        title={t('conf.title')}
        footer={
          <a href={lampacDocs()} target="_blank" rel="noreferrer">
            {t('conf.guide')}
          </a>
        }
      >
        <ListRow label={t('conf.unavailable')} hint={why} />
      </GroupedSection>
    )
  }
  const saved = (next: Conf, name = '') => {
    setConf(next)
    setUnlisted(next.unlisted ? name : '')
    setSource(null)
    setProxy(false)
    onSaved?.()
  }
  return (
    <>
      <GroupedSection title={t('conf.title')} footer={t('conf.footer')}>
        {conf.sources.map((s) => (
          <ListLinkRow key={s.name} label={s.name} value={sourceValue(s, t)} onOpen={() => setSource(s)} />
        ))}
        <ListLinkRow label={t('conf.add')} onOpen={() => setSource(NEW)} />
        {conf.proxy.manual ? (
          <ListRow label={t('conf.proxy')} hint={t('conf.proxy.manual')} />
        ) : (
          <ListLinkRow label={t('conf.proxy')} value={conf.proxy.url || t('conf.proxy.none')} onOpen={() => setProxy(true)} />
        )}
      </GroupedSection>
      <div className={m.subtitle} role="status">
        {unlisted && t('conf.unlisted', { name: unlisted })}
      </div>
      {source && <SourceSheet source={source} onClose={() => setSource(null)} onSaved={saved} />}
      {proxy && <ProxySheet proxy={conf.proxy} onClose={() => setProxy(false)} onSaved={saved} />}
    </>
  )
}

/** A form in a sheet: «Удалить» (what is there already), «Отменить», «Сохранить». */
function FormSheet({ title, ready, save, remove, onClose, onSaved, children }: {
  title: string
  ready: boolean
  save: () => Promise<Conf>
  remove?: () => Promise<Conf>
  onClose: () => void
  onSaved: (c: Conf) => void
  children: ReactNode
}) {
  const t = useT()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const run = async (what: () => Promise<Conf>) => {
    if (busy) return
    setBusy(true)
    setError('')
    try {
      onSaved(await what())
    } catch (e) {
      setError(errorText(e, t('settings.saveFailed')))
      setBusy(false)
    }
  }
  return (
    <Sheet
      title={title}
      role="dialog"
      size="wide"
      busy={busy}
      onCancel={onClose}
      actions={[
        ...(remove ? [{ label: t('conf.remove'), kind: 'destructive' as const, disabled: busy, run: () => void run(remove) }] : []),
        { label: t('conf.cancel'), kind: 'cancel', run: onClose },
        { label: t('lampac.save'), kind: 'primary', disabled: busy || !ready, run: () => void run(save) },
      ]}
    >
      <form
        className={m.form}
        onSubmit={(e) => {
          e.preventDefault()
          if (ready) void run(save)
        }}
      >
        {children}
        {error && (
          <div className={m.problem} role="alert">
            {error}
          </div>
        )}
        {/* Enter in a field saves; the sheet's own button is outside the form */}
        <button type="submit" hidden />
      </form>
    </Sheet>
  )
}

function SourceSheet({ source, onClose, onSaved }: { source: LampacConfSource; onClose: () => void; onSaved: (c: Conf, name: string) => void }) {
  const t = useT()
  const fresh = source.name === ''
  const [name, setName] = useState(source.name)
  const [kind, setKind] = useState<LampacSignIn>(source.kind)
  const [login, setLogin] = useState(source.login)
  const [secret, setSecret] = useState('')
  const [proxy, setProxy] = useState(source.proxy)
  const kept = source.secretSet && source.kind === kind
  const ready = name.trim() !== '' && (kind === '' ? proxy : (secret !== '' || kept) && (kind === 'token' || login.trim() !== ''))
  return (
    <FormSheet
      title={fresh ? t('conf.new') : source.name}
      ready={ready}
      save={() => saveLampacConfSource({ name: name.trim(), kind, login: login.trim(), proxy, ...(secret !== '' ? { secret } : {}) })}
      remove={fresh ? undefined : () => removeLampacConfSource(source.name)}
      onClose={onClose}
      onSaved={(c) => onSaved(c, name.trim())}
    >
      {fresh && (
        <TextField label={t('conf.name')} hint={t('conf.name.hint')} value={name} autoFocus autoCapitalize="off" autoCorrect="off" spellCheck={false} onChange={(e) => setName(e.target.value)} />
      )}
      <div className={m.formRow}>
        <span>{t('conf.signIn')}</span>
        <Select
          label={t('conf.signIn')}
          placement="bottom-end"
          value={kind}
          options={[
            { value: 'login', label: t('conf.login') },
            { value: 'token', label: t('conf.token') },
            { value: '', label: t('conf.noSignIn') },
          ]}
          onChange={(v: LampacSignIn) => {
            setKind(v)
            setSecret('')
          }}
        />
      </div>
      {kind === 'login' && <TextField label={t('conf.loginField')} value={login} autoComplete="off" autoCapitalize="off" autoCorrect="off" spellCheck={false} onChange={(e) => setLogin(e.target.value)} />}
      {kind !== '' && (
        <TextField
          key={kind}
          label={kind === 'token' ? t('conf.token') : t('conf.password')}
          type="password"
          revealable
          autoComplete="new-password"
          value={secret}
          placeholder={kept ? t('lampac.auth.kept') : ''}
          onChange={(e) => setSecret(e.target.value)}
        />
      )}
      <div className={m.formRow}>
        <span>{t('conf.useProxy')}</span>
        <Toggle label={t('conf.useProxy')} checked={proxy} onChange={setProxy} />
      </div>
    </FormSheet>
  )
}

function ProxySheet({ proxy, onClose, onSaved }: { proxy: Conf['proxy']; onClose: () => void; onSaved: (c: Conf) => void }) {
  const t = useT()
  const [url, setUrl] = useState(proxy.url)
  const [username, setUsername] = useState(proxy.username)
  const [password, setPassword] = useState('')
  return (
    <FormSheet
      title={t('conf.proxy')}
      ready={url.trim() !== ''}
      save={() => saveLampacConfProxy({ url: url.trim(), username: username.trim(), ...(password !== '' ? { password } : {}) })}
      remove={proxy.url ? () => saveLampacConfProxy({ url: '', username: '' }) : undefined}
      onClose={onClose}
      onSaved={onSaved}
    >
      <TextField label={t('conf.proxy.address')} value={url} placeholder="socks5://192.0.2.10:1080" autoFocus inputMode="url" autoCapitalize="off" autoCorrect="off" spellCheck={false} onChange={(e) => setUrl(e.target.value)} />
      <TextField label={t('conf.loginField')} value={username} autoComplete="off" autoCapitalize="off" autoCorrect="off" spellCheck={false} onChange={(e) => setUsername(e.target.value)} />
      <TextField
        label={t('conf.password')}
        type="password"
        revealable
        autoComplete="new-password"
        value={password}
        placeholder={proxy.passwordSet ? t('lampac.auth.kept') : ''}
        onChange={(e) => setPassword(e.target.value)}
      />
    </FormSheet>
  )
}
