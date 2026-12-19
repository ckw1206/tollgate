import { useState } from 'react'
import { api, short, when } from '../api'
import { useAuth } from '../auth'
import CreateUserDialog from '../components/CreateUserDialog'
import EditUserDialog from '../components/EditUserDialog'
import InviteDialog from '../components/InviteDialog'
import { Badge, Button, ErrorText, PageHeader, RowActions, rowsOf, SecretDialog, Table, useLoad } from '../components/ui'
import { PEOPLE_TABS } from '../Layout'
import type { Group, User } from '../types'

// modelsText: "All (via group)", "N via group", or "N via group + a, b" (extra grants).
function modelsText(u: User, g: Group | undefined) {
  if (!g) return '—'
  if (!g.models.length) return 'All (via group)'
  const base = `${g.models.length} via group`
  return u.extra_models.length ? `${base} + ${u.extra_models.join(', ')}` : base
}

// userStatus: disabled wins — an admin's explicit action — then pending, then active.
export function userStatus(u: { pending: boolean; disabled: boolean }): 'pending' | 'disabled' | 'active' {
  if (u.disabled) return 'disabled'
  if (u.pending) return 'pending'
  return 'active'
}

// signInMethod: how the account can sign in, for the Users table.
export function signInMethod(u: { has_password: boolean; google_linked: boolean }): string {
  if (u.google_linked) return u.has_password ? 'Password + Google' : 'Google'
  return 'Password'
}

const statusTone = { pending: 'warning', disabled: 'error', active: 'success' } as const

export default function Users() {
  const { me, can } = useAuth()
  const users = useLoad<User[]>('/console/api/v1/users')
  const groups = useLoad<Group[]>('/console/api/v1/groups')
  const writable = can('users:write')
  const [inviting, setInviting] = useState(false)
  const [url, setUrl] = useState('')
  const [creating, setCreating] = useState(false)
  const [editing, setEditing] = useState<User | null>(null)
  const [approveError, setApproveError] = useState('')
  const [created, setCreated] = useState<{ email: string; password: string } | null>(null)

  const approve = (u: User) => {
    setApproveError('')
    void api('/console/api/v1/users/' + u.id, { method: 'PUT', body: { pending: false } }).then(
      () => users.reload(),
      (e: Error) => setApproveError(e.message),
    )
  }

  const groupOf = (u: User) => groups.data?.find((g) => g.id === u.group_id)
  const groupName = (id: string) => groups.data?.find((g) => g.id === id)?.name ?? short(id)
  const editable = (u: User) => writable && u.id !== me?.user.id // never your own row

  return (
    <>
      <PageHeader
        title="Users & groups"
        tabs={PEOPLE_TABS}
        description="Create an account directly, send a one-time invite link, or let users sign in with Google — those wait for approval."
      >
        {writable && <Button disabled={!groups.data} onClick={() => setCreating(true)}>Create user</Button>}
        {can('invites:write') && <Button variant="ghost" disabled={!groups.data} onClick={() => setInviting(true)}>Invite user</Button>}
      </PageHeader>
      <div className="mb-4">
        <ErrorText>{users.error}</ErrorText>
        <ErrorText>{approveError}</ErrorText>
      </div>
      <Table
        rows={rowsOf(users)}
        empty="No users yet."
        cols={[
          { head: 'Name', cell: (u) => u.name || u.email },
          { head: 'Email', cell: (u) => u.email },
          { head: 'Role', cell: (u) => u.role },
          { head: 'Group', cell: (u) => groupName(u.group_id) },
          { head: 'Models', cell: (u) => modelsText(u, groupOf(u)) },
          { head: 'Sign-in', cell: (u) => signInMethod(u) },
          { head: 'Joined', cell: (u) => when(u.created_at) },
          { head: 'Status', cell: (u) => <Badge tone={statusTone[userStatus(u)]}>{userStatus(u)}</Badge> },
          {
            head: '',
            cell: (u) =>
              (writable && u.pending) || editable(u) ? (
                <RowActions>
                  {writable && u.pending && (
                    <Button size="sm" onClick={() => void approve(u)}>Approve</Button>
                  )}
                  {editable(u) && (
                    <Button size="sm" variant="ghost" onClick={() => setEditing(u)}>Edit</Button>
                  )}
                </RowActions>
              ) : null,
          },
        ]}
      />
      {inviting && groups.data && (
        <InviteDialog
          groups={groups.data}
          onClose={() => setInviting(false)}
          onCreated={(u) => {
            setInviting(false)
            setUrl(u)
          }}
        />
      )}
      {creating && groups.data && (
        <CreateUserDialog
          groups={groups.data}
          onClose={() => setCreating(false)}
          onCreated={(email, password) => {
            setCreating(false)
            setCreated({ email, password })
            users.reload()
          }}
        />
      )}
      {editing && (
        <EditUserDialog
          user={editing}
          groups={groups.data ?? []}
          onClose={() => setEditing(null)}
          onSaved={() => {
            setEditing(null)
            users.reload()
          }}
        />
      )}
      {url && <SecretDialog title="Invite link" body="Send this link to the invitee. It works once." value={url} onClose={() => setUrl('')} />}
      {created && (
        <SecretDialog
          title={`Password for "${created.email}"`}
          body={`Send this to ${created.email}. They sign in with it.`}
          value={created.password}
          onClose={() => setCreated(null)}
        />
      )}
    </>
  )
}
