import { useEffect, useRef, useState } from 'react'
import type { FormEvent } from 'react'
import { api, errorText } from './api'

type Challenge = { challenge: string; expires_in: number; retry_after: number }

export function PasswordReset({ email, onBack, onComplete }: { email: string; onBack: () => void; onComplete: () => void }) {
  const [step, setStep] = useState<'send' | 'code' | 'password'>('send')
  const [challenge, setChallenge] = useState('')
  const [grant, setGrant] = useState('')
  const [code, setCode] = useState('')
  const [password, setPassword] = useState('')
  const [repeat, setRepeat] = useState('')
  const [error, setError] = useState('')
  const [pending, setPending] = useState(false)
  const busy = useRef(false)
  const [retryAt, setRetryAt] = useState(0)
  const [expiresAt, setExpiresAt] = useState(0)
  const [now, setNow] = useState(() => Date.now())
  const heading = useRef<HTMLHeadingElement>(null)
  const request = useRef<AbortController | null>(null)
  useEffect(() => { const timer = window.setInterval(() => setNow(Date.now()), 1000); return () => window.clearInterval(timer) }, [])
  useEffect(() => () => request.current?.abort(), [])
  useEffect(() => { heading.current?.focus() }, [step])
  const retry = Math.max(0, Math.ceil((retryAt - now) / 1000))
  const remaining = Math.max(0, Math.ceil((expiresAt - now) / 1000))

  async function perform(action: (signal: AbortSignal) => Promise<void>) {
    if (busy.current) return
    busy.current = true; setPending(true); setError('')
    const controller = new AbortController(); request.current = controller
    try { await action(controller.signal) }
    catch (e) {
      if (!controller.signal.aborted) {
        setError(errorText(e))
        const response = (e as { response?: { data?: { error?: string } } }).response
        if (response?.data?.error === 'reset_cooldown') setRetryAt(Date.now() + 60_000)
        if (response?.data?.error === 'invalid_reset_code' && step === 'password') { setStep('code'); setGrant(''); setCode('') }
      }
    }
    finally { busy.current = false; if (!controller.signal.aborted) setPending(false) }
  }
  function send() {
    void perform(async signal => {
      const { data } = await api.post<Challenge>('/auth/password-reset/request', { email }, { signal })
      setChallenge(data.challenge); setGrant(''); setCode(''); setStep('code')
      setRetryAt(Date.now() + data.retry_after * 1000); setExpiresAt(Date.now() + data.expires_in * 1000); setNow(Date.now())
    })
  }
  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (step === 'send') { send(); return }
    if (step === 'code') {
      if (!/^\d{4}$/.test(code)) { setError('Введите 4 цифры из письма.'); return }
      void perform(async signal => {
        const { data } = await api.post<{ grant: string }>('/auth/password-reset/verify', { challenge, code }, { signal })
        setGrant(data.grant); setStep('password'); setExpiresAt(Date.now() + 300_000)
      })
      return
    }
    if (password.length < 12 || new TextEncoder().encode(password).length > 72) { setError('Введите пароль от 12 символов, не более 72 байт.'); return }
    if (password !== repeat) { setError('Пароли не совпадают.'); return }
    void perform(async signal => {
      await api.post('/auth/password-reset/complete', { challenge, grant, password }, { signal })
      onComplete()
    })
  }
  return <>
    <h1 ref={heading} tabIndex={-1}>Изменить пароль</h1>
    <p className="z-muted">{step === 'send' ? 'Отправим код подтверждения на почту из формы:' : step === 'code' ? 'Если аккаунт с этой почтой существует, письмо с кодом отправлено на:' : 'Придумайте новый пароль для аккаунта:'}</p>
    <p className="z-reset-email">{email}</p>
    <form noValidate className="z-auth-form" onSubmit={submit}>
      {step === 'code' && <>
        <label>Код из письма<input name="reset_code" type="text" inputMode="numeric" autoComplete="one-time-code" pattern="[0-9]{4}" maxLength={4} required value={code} disabled={pending} onChange={event => setCode(event.target.value.replace(/\D/g, '').slice(0, 4))} placeholder="0000" /></label>
        <p className="z-field-help" role="status">{remaining > 0 ? `Код действует ещё ${Math.floor(remaining / 60)}:${String(remaining % 60).padStart(2, '0')}. Не более 5 попыток.` : 'Код истёк. Запросите новый.'}</p>
      </>}
      {step === 'password' && <>
        <label>Новый пароль<input name="new_password" type="password" autoComplete="new-password" minLength={12} required value={password} disabled={pending} onChange={event => setPassword(event.target.value)} placeholder="Не менее 12 символов" /></label>
        <label>Повторите новый пароль<input name="repeat_password" type="password" autoComplete="new-password" required value={repeat} disabled={pending} onChange={event => setRepeat(event.target.value)} /></label>
        <p className="z-field-help">От 12 символов, не более 72 байт. После изменения все сеансы будут завершены.</p>
      </>}
      {error && <p className="notice" role="alert">{error}</p>}
      <button className="primary" disabled={pending || (step === 'code' && remaining === 0) || (step === 'send' && retry > 0)}>{pending ? 'Подождите…' : step === 'send' ? retry > 0 ? `Повторить через ${retry} с` : 'Отправить код' : step === 'code' ? 'Подтвердить код' : 'Сохранить новый пароль'}</button>
    </form>
    {step === 'code' && <button type="button" className="z-auth-switch" disabled={pending || retry > 0} onClick={send}>{retry > 0 ? `Отправить повторно через ${retry} с` : 'Отправить код повторно'}</button>}
    <button type="button" className="z-auth-switch" disabled={pending} onClick={onBack}>Назад ко входу и регистрации</button>
  </>
}
