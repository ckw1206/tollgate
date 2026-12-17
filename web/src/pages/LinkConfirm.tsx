import { useState, type FormEvent } from 'react'
import { useNavigate, useSearchParams } from 'react-router-dom'
import { api } from '../api'
import { useAuth } from '../auth'
import { AuthShell, LandingField, useLanding } from '../components/LandingShell'
import { Button, ErrorText } from '../components/ui'

// LinkConfirm serves /link: the Google callback landed here because the email matches an
// existing local account. The account's password proves ownership before the link is made;
// on success the endpoint has started the session and we enter the console.
export default function LinkConfirm() {
  const { refresh } = useAuth()
  const navigate = useNavigate()
  const landing = useLanding()
  const [params] = useSearchParams()
  const token = params.get('token') ?? ''
  const [password, setPassword] = useState('')
  const [error, setError] = useState(token ? '' : 'This link is invalid — sign in with Google again to get a new one.')
  const [busy, setBusy] = useState(false)

  const submit = async (e: FormEvent) => {
    e.preventDefault()
    setBusy(true)
    setError('')
    try {
      await api('/auth/google/link', { method: 'POST', body: { token, password } })
      await refresh() // the endpoint started the session; RequireAuth needs `me` to enter the console
      navigate('/', { replace: true })
    } catch (err) {
      setError((err as Error).message) // server message verbatim, incl. the 429 lockout
      setBusy(false)
    }
  }

  return (
    <AuthShell info={landing}>
      <form onSubmit={submit} className="flex flex-col gap-4">
        <div className="flex flex-col gap-1">
          <h1 className="text-xl font-semibold">Link Google account</h1>
          <span className="text-[13px] text-muted-foreground">
            An account with this email already exists. Enter its password to link your Google account.
          </span>
        </div>
        <LandingField label="Password" type="password" autoComplete="current-password" required value={password} onChange={(e) => setPassword(e.target.value)} />
        <ErrorText>{error}</ErrorText>
        <Button type="submit" disabled={!token || busy}>{busy ? 'Linking…' : 'Link Google account'}</Button>
      </form>
    </AuthShell>
  )
}
