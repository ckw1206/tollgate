import { useState, type FormEvent } from 'react'
import { api, short, when } from '../api'
import { useAuth } from '../auth'
import KeyDialog from '../components/KeyDialog'
import { BudgetCell, limitText } from '../components/LimitsFields'
import {
  Badge, Button, ConfirmDialog, DetailPanel, ErrorText, Modal, ModalFooter, PageHeader, RowActions, rowsOf, SecretDialog,
  Segmented, Table, useLoad, type Tone,
} from '../components/ui'
import type { ApiKey, Group, User } from '../types'

const DAY = 86_400_000

type Status = 'active' | 'expired' | 'rotating' | 'revoked'

export function keyStatus(k: ApiKey, now = Date.now()): Status {
  if (k.revoked_at) return 'revoked'
  if (k.expires_at && new Date(k.expires_at).getTime() <= now) return 'expired'
  if (k.rotated_at) return 'rotating'
  return 'active'
}

const tone: Record<Status, Tone> = { active: 'success', expired: 'warning', rotating: 'warning', revoked: 'error' }
export const STATUS_OPTIONS: { value: Status | 'all'; label: string }[] = [
  { value: 'all', label: 'All' },
  { value: 'active', label: 'Active' },
  { value: 'rotating', label: 'Rotating' },
  { value: 'expired', label: 'Expired' },
  { value: 'revoked', label: 'Revoked' },
]

const GRACE = [
  { value: 0, label: 'Revoke now' },
  { value: 3600, label: '1 hour' },
  { value: 86400, label: '24 hours' },
  { value: 604800, label: '7 days' },
]

// stopsAt mirrors the server: min(expires_at, now + grace).
function stopsAt(k: ApiKey, grace: number) {
  const g = Date.now() + grace * 1000
  return k.expires_at ? Math.min(g, new Date(k.expires_at).getTime()) : g
}

export default function Keys() {
  const { can } = useAuth()
  const keys = useLoad<ApiKey[]>('/console/api/v1/keys')
  const users = useLoad<User[]>(can('users:read') ? '/console/api/v1/users' : null)
  const groups = useLoad<Group[]>('/console/api/v1/groups')
  const [editing, setEditing] = useState<ApiKey | 'new' | null>(null)
  const [secret, setSecret] = useState<{ title: string; raw: string; until?: string } | null>(null)
  const [revoking, setRevoking] = useState<ApiKey | null>(null)
  const [deleting, setDeleting] = useState<ApiKey | null>(null)
  const [rotating, setRotating] = useState<ApiKey | null>(null)
  const [grace, setGrace] = useState(86400)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const [statusFilter, setStatusFilter] = useState<Status | 'all'>('all')

  const email = (id: string) => users.data?.find((u) => u.id === id)?.email ?? short(id)
  const groupName = (id: string) => groups.data?.find((g) => g.id === id)?.name ?? short(id)
  const open = (k: ApiKey | 'new') => setEditing(k)

  const openRotate = (k: ApiKey) => {
    setRotating(k)
    setGrace(86400)
    setError('')
  }

  const rotate = async (e: FormEvent) => {
    e.preventDefault()
    if (!rotating) return
    setBusy(true)
    setError('')
    try {
      const res = await api<{ raw: string; old: ApiKey }>(`/console/api/v1/keys/${rotating.id}/rotate`, { method: 'POST', body: { grace_seconds: grace } })
      setSecret({ title: `New key for "${rotating.alias}"`, raw: res.raw, until: grace > 0 ? when(res.old.expires_at) : undefined })
      setRotating(null)
      keys.reload()
    } catch (err) {
      setError((err as Error).message)
      if ((err as { status?: number }).status === 404) keys.reload()
    } finally {
      setBusy(false)
    }
  }

  const writable = can('keys:write_own')
  const actions = (k: ApiKey) => {
    if (!writable) return null
    const s = keyStatus(k)
    const del = (s === 'revoked' || s === 'expired')
      ? <Button size="sm" variant="ghost" onClick={() => setDeleting(k)}>Delete</Button>
      : null
    if (s === 'revoked') return <RowActions>{del}</RowActions>
    const revoke = <Button size="sm" variant="danger" onClick={() => setRevoking(k)}>{s === 'rotating' ? 'Revoke now' : 'Revoke'}</Button>
    // A rotated key never gets Edit or Rotate, even after it expires: Edit could push its expiry out again.
    if (k.rotated_at) return <RowActions>{revoke}{del}</RowActions>
    return (
      <RowActions>
        <Button size="sm" variant="ghost" onClick={() => open(k)}>Edit</Button>
        {s === 'active' && <Button size="sm" variant="ghost" onClick={() => openRotate(k)}>Rotate</Button>}
        {revoke}
        {del}
      </RowActions>
    )
  }

  const expiringSoon = (k: ApiKey) => {
    if (keyStatus(k) === 'rotating') return <div className="text-xs font-normal text-warning-foreground">Expires {when(k.expires_at)}</div>
    if (!k.expires_at || keyStatus(k) !== 'active') return null
    const days = Math.ceil((new Date(k.expires_at).getTime() - Date.now()) / DAY)
    return days <= 7 ? <div className="text-xs font-normal text-warning-foreground">Expires in {days} {days === 1 ? 'day' : 'days'}</div> : null
  }

  const regen = grace === 0
  const rows = rowsOf(keys)
  const filtered = rows === null ? null : rows.filter((k) => statusFilter === 'all' || keyStatus(k) === statusFilter)
  const empty = statusFilter === 'all' ? 'No API keys yet.' : `No ${statusFilter} keys yet.`
  return (
    <>
      <PageHeader title="API keys">{writable && <Button onClick={() => open('new')}>New key</Button>}</PageHeader>
      <div className="mb-4"><ErrorText>{keys.error}</ErrorText></div>
      <div className="mb-4">
        <Segmented label="Filter keys by status" value={statusFilter} onChange={setStatusFilter} options={STATUS_OPTIONS} />
      </div>
      <Table
        rows={filtered}
        empty={empty}
        rowKey={(k) => k.id}
        rowLabel={(k) => k.alias}
        expand={(k) => (
          <DetailPanel
            items={[
              { label: 'Group', value: groupName(k.group_id) },
              { label: 'Budget', value: <BudgetCell l={k} /> },
              { label: 'RPM / TPM', value: `${limitText(k.rpm_limit)} / ${limitText(k.tpm_limit)}` },
              { label: 'Allowed models', value: k.models.length ? k.models.join(', ') : 'all' },
              { label: 'Expires', value: k.expires_at ? when(k.expires_at) : 'never' },
              { label: 'Created', value: when(k.created_at) },
            ]}
            actions={actions(k)}
          />
        )}
        cols={[
          { head: 'Alias', cell: (k) => <div>{k.alias}{expiringSoon(k)}</div> },
          { head: 'Key', cell: (k) => <code className="font-mono text-xs">{k.key_prefix}…</code> },
          ...(can('keys:read_all') ? [{ head: 'Owner', cell: (k: ApiKey) => email(k.user_id) }] : []),
          { head: 'Budget (USD)', cell: (k) => <BudgetCell l={k} /> },
          { head: 'Last used', cell: (k) => when(k.last_used_at) },
          { head: 'Status', cell: (k) => <Badge tone={tone[keyStatus(k)]}>{keyStatus(k)}</Badge> },
        ]}
      />

      {editing && (
        <KeyDialog
          apiKey={editing}
          groups={groups.data ?? []}
          canBillingGroup={can('keys:write_all')}
          onClose={() => setEditing(null)}
          onSaved={({ raw }) => {
            setEditing(null)
            if (raw) setSecret({ title: 'Your new API key', raw })
            keys.reload()
          }}
        />
      )}

      {rotating && (
        <Modal title={`Rotate "${rotating.alias}"?`} onClose={() => setRotating(null)}>
          <form onSubmit={rotate} className="space-y-4 text-sm">
            <p className="text-muted-foreground">
              A new key is created with the same models, group, budget, limits and expiry. Spend counters start at the old key's current value.
              {regen && ' Clients using the old key will stop working immediately.'}
            </p>
            <div className="space-y-1">
              <div className="font-medium">Old key keeps working for</div>
              <Segmented label="Old key keeps working for" value={grace} onChange={setGrace} options={GRACE} />
            </div>
            {rotating.expires_at && (
              <p className="text-xs text-muted-foreground">The new key keeps this expiry ({when(rotating.expires_at)}). Edit it afterwards to extend.</p>
            )}
            {!regen && (
              <p className="text-xs text-muted-foreground">
                Old key <code className="font-mono">{rotating.key_prefix}…</code> stops at {when(new Date(stopsAt(rotating, grace)).toISOString())}. If it already expires sooner, the sooner time wins.
              </p>
            )}
            <ErrorText>{error}</ErrorText>
            <ModalFooter>
              <Button type="button" variant="ghost" onClick={() => setRotating(null)}>Cancel</Button>
              <Button variant={regen ? 'danger' : 'primary'} disabled={busy}>
                {busy ? (regen ? 'Regenerating…' : 'Rotating…') : regen ? 'Regenerate key' : 'Rotate key'}
              </Button>
            </ModalFooter>
          </form>
        </Modal>
      )}

      {revoking && (
        <ConfirmDialog
          title={`Revoke "${revoking.alias}"?`}
          body="Clients using it will stop working immediately."
          confirm="Revoke"
          onConfirm={() => api(`/console/api/v1/keys/${revoking.id}`, { method: 'DELETE' }).finally(keys.reload)}
          onClose={() => setRevoking(null)}
        />
      )}

      {deleting && (
        <ConfirmDialog
          title={`Delete "${deleting.alias}"?`}
          body="This removes it from the console list for good while its spend history stays in the totals."
          confirm="Delete"
          onConfirm={() => api(`/console/api/v1/keys/${deleting.id}/archive`, { method: 'POST' }).finally(keys.reload)}
          onClose={() => setDeleting(null)}
        />
      )}

      {secret && (
        <SecretDialog title={secret.title} body="Copy it now. It won't be shown again." value={secret.raw} onClose={() => setSecret(null)}>
          {secret.until && <p className="mt-3 bg-warning px-3 py-2 text-xs text-warning-foreground">Old key works until {secret.until}.</p>}
        </SecretDialog>
      )}
    </>
  )
}
