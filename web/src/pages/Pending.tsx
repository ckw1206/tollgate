import { useAuth } from '../auth'
import { Button } from '../components/ui'

// Pending replaces the console for accounts an admin hasn't approved yet. The server
// walls every console route off for them too (Sessions.Require), so this page is all
// they can reach. "Check again" re-fetches /auth/me; when the flag flips, RequireAuth
// renders the console instead.
export default function Pending() {
  const { refresh, logout } = useAuth()
  return (
    <div className="flex min-h-screen items-center justify-center p-6">
      <div className="flex w-full max-w-sm flex-col items-start gap-3 rounded-md border border-border bg-background p-6">
        <h1 className="text-xl font-semibold">Awaiting approval</h1>
        <p className="text-sm text-muted-foreground">
          Your account is waiting for an administrator to approve it. Nothing will work until then.
        </p>
        <div className="flex gap-2">
          <Button onClick={() => void refresh()}>Check again</Button>
          <Button variant="ghost" onClick={() => void logout()}>Sign out</Button>
        </div>
      </div>
    </div>
  )
}
