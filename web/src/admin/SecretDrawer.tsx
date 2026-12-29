import { useId, useRef, useState, type ClipboardEvent, type FormEvent } from 'react'
import { putSecret, type Secret, type SecretPath, type SecretScope } from '../api/client'
import { Drawer } from '../components/Drawer'
import { Icon, type IconName } from '../components/Icon'
import { Button, Notice } from '../components/ui'
import { findProblem } from '../lib/secrets'
import { useProtectedChange, type RunWithStepUp } from '../lib/stepUp'
import { useResource } from '../lib/useResource'

const field =
  'h-9 w-full min-w-0 rounded-lg border border-line-strong bg-surface px-2.5 text-[13px] placeholder:text-faint focus:border-mint/60 focus:outline-none'

interface Row {
  id: number
  key: string
  value: string
  revealed: boolean
}

function IconButton({ icon, label, ...props }: { icon: IconName; label: string; onClick: () => void; disabled?: boolean }) {
  return (
    <button
      type="button"
      aria-label={label}
      title={label}
      {...props}
      className="grid size-9 shrink-0 place-items-center rounded-lg border border-line text-faint hover:text-ink disabled:opacity-40"
    >
      <Icon name={icon} className="size-4" />
    </button>
  )
}

function ValueField({ row, name, onChange }: { row: Row; name: string; onChange: (value: string) => void }) {
  const label = `Value of ${name}`
  const lines = row.value.split('\n').length
  if (row.revealed) {
    return (
      <textarea
        aria-label={label}
        value={row.value}
        rows={Math.min(8, lines)}
        spellCheck={false}
        autoComplete="off"
        autoCapitalize="off"
        onChange={(event) => onChange(event.target.value)}
        className={`${field} h-auto min-h-9 py-[7px] font-mono text-[12.5px]`}
      />
    )
  }
  // A password field has one line. It would silently remove the line breaks of
  // a certificate or key.
  if (lines > 1) {
    return <input type="text" aria-label={label} readOnly value={`•••••••• (${lines} lines, show to edit)`} className={`${field} text-muted`} />
  }
  const paste = (event: ClipboardEvent) => {
    const text = event.clipboardData.getData('text').replace(/\r\n?/g, '\n')
    if (!text.trimEnd().includes('\n')) return
    event.preventDefault()
    onChange(text)
  }
  return (
    <input
      type="password"
      aria-label={label}
      value={row.value}
      placeholder="Enter a value"
      autoComplete="new-password"
      onPaste={paste}
      onChange={(event) => onChange(event.target.value)}
      className={`${field} font-mono`}
    />
  )
}

interface Props {
  /** The secret to update. Without one, the drawer adds a secret. */
  secret?: Secret
  run: RunWithStepUp
  onClose: () => void
  onSaved: (secret: Secret) => void
  /** Called if the server has refused the change. */
  onFailed: () => void
}

/** Adds a secret or stores a new version of one. Values only go to the server, never back. */
export function SecretDrawer({ secret, run, onClose, onSaved, onFailed }: Props) {
  const form = useId()
  const { data: list } = useResource('/api/v1/admin/secrets')
  const [path, setPath] = useState<SecretPath>(secret ?? { scope: 'apps', target: '', topic: '' })
  const keys = secret && secret.keys.length > 0 ? secret.keys : ['']
  const [rows, setRows] = useState<Row[]>(keys.map((key, id) => ({ id, key, value: '', revealed: false })))
  const nextRow = useRef(rows.length)
  const { busy: saving, failure, setFailure, submit } = useProtectedChange(run, onFailed)

  const update = (id: number, change: Partial<Row>) => setRows((previous) => previous.map((row) => (row.id === id ? { ...row, ...change } : row)))
  const fullPath = `secret/${path.scope}/${path.target || '<name>'}/${path.topic || '<topic>'}`

  const save = (event: FormEvent) => {
    event.preventDefault()
    if (saving) return
    const problem = !secret && list?.secrets.some((other) => other.path === fullPath) ? 'This secret exists already. Close this panel and update it instead.' : findProblem(path, rows)
    setFailure(problem)
    if (problem) return
    void submit(() => putSecret(path, Object.fromEntries(rows.map(({ key, value }) => [key, value])), secret?.version ?? 0), onSaved)
  }

  return (
    <Drawer
      title={secret ? 'Update secret' : 'Add secret'}
      subtitle={fullPath}
      closeOnBackdrop={false}
      onClose={() => !saving && onClose()}
      footer={
        <>
          <p className="min-w-0 flex-1 text-[12px] text-faint">{secret ? `Replaces version ${secret.version}` : 'Creates version 1'}</p>
          <Button disabled={saving} onClick={onClose}>
            Cancel
          </Button>
          <Button type="submit" form={form} kind="primary" disabled={saving}>
            {saving ? 'Saving…' : 'Save secret'}
          </Button>
        </>
      }
    >
      <form id={form} onSubmit={save} noValidate>
        {failure && <Notice tone="fail">{failure}</Notice>}
        <Notice tone="warn">
          Values are write-only: Nodekeep never displays the ones that are stored.{' '}
          {secret && 'The new version consists of exactly the keys below, so enter a value for each key that you want to keep.'}
        </Notice>
        {!secret && (
          <div className="mb-4 grid gap-3 sm:grid-cols-[120px_1fr_1fr]">
            <label className="text-[12px] text-muted">
              Scope
              <select className={`${field} mt-1`} value={path.scope} onChange={(event) => setPath({ ...path, scope: event.target.value as SecretScope })}>
                <option value="apps">Apps</option>
                <option value="platform">Platform</option>
              </select>
            </label>
            <label className="text-[12px] text-muted">
              {path.scope === 'apps' ? 'App' : 'Service'}
              <input
                className={`${field} mt-1 font-mono`}
                value={path.target}
                placeholder={path.scope === 'apps' ? 'budget' : 'traefik'}
                autoCapitalize="off"
                autoComplete="off"
                spellCheck={false}
                onChange={(event) => setPath({ ...path, target: event.target.value.trim() })}
              />
            </label>
            <label className="text-[12px] text-muted">
              Topic
              <input
                className={`${field} mt-1 font-mono`}
                value={path.topic}
                placeholder="db"
                autoCapitalize="off"
                autoComplete="off"
                spellCheck={false}
                onChange={(event) => setPath({ ...path, topic: event.target.value.trim() })}
              />
            </label>
          </div>
        )}
        <h3 className="section-label mb-2">Keys and values</h3>
        <ul className="flex flex-col gap-2.5">
          {rows.map((row, index) => {
            const name = row.key || `key ${index + 1}`
            return (
              <li key={row.id} className="flex flex-wrap items-start gap-2 rounded-xl border border-line bg-surface p-2.5">
                <input
                  aria-label={`Name of key ${index + 1}`}
                  className={`${field} basis-full font-mono`}
                  value={row.key}
                  placeholder="DB_PASSWORD"
                  autoCapitalize="characters"
                  autoComplete="off"
                  spellCheck={false}
                  onChange={(event) => update(row.id, { key: event.target.value.trim().toUpperCase() })}
                />
                <div className="min-w-0 flex-1">
                  <ValueField row={row} name={name} onChange={(value) => update(row.id, { value })} />
                </div>
                <IconButton
                  icon={row.revealed ? 'eyeOff' : 'eye'}
                  label={`${row.revealed ? 'Hide' : 'Show'} the value of ${name}`}
                  onClick={() => update(row.id, { revealed: !row.revealed })}
                />
                <IconButton
                  icon="trash"
                  label={`Remove ${name}`}
                  disabled={rows.length === 1}
                  onClick={() => setRows((previous) => previous.filter(({ id }) => id !== row.id))}
                />
              </li>
            )
          })}
        </ul>
        <div className="mt-2.5">
          <Button icon="plus" onClick={() => setRows([...rows, { id: nextRow.current++, key: '', value: '', revealed: false }])}>
            Add key
          </Button>
        </div>
      </form>
    </Drawer>
  )
}
