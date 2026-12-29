import { useState } from 'react'
import type { Secret, SecretsStatus, SecurityScan } from '../api/client'
import { Icon } from '../components/Icon'
import { Tabs } from '../components/Tabs'
import { Badge, Button, Card, Empty, ErrorLine, FilterButtons, Notice, Pill } from '../components/ui'
import { matches } from '../lib/filter'
import { dayAndTime } from '../lib/format'
import { usePosture } from '../lib/maintenance'
import { useSearchParam } from '../lib/router'
import { openbaoState, secretCount, secretsUsable, useSecretsStatus } from '../lib/secrets'
import { useStepUp, useStepUpFailed } from '../lib/stepUp'
import { useResource } from '../lib/useResource'
import { DeleteSecretModal } from './DeleteSecretModal'
import { PageHeader } from './PageHeader'
import { PostureSection } from './PostureSection'
import { SecretDrawer } from './SecretDrawer'
import { StepUpBadge } from './StepUpBadge'
import { StepUpModal } from './StepUpModal'

const REFRESH_MS = 30_000

const filters = [
  { value: 'all', label: 'All' },
  { value: 'platform', label: 'Platform' },
  { value: 'apps', label: 'Apps' },
] as const

type Filter = (typeof filters)[number]['value']

function StatusBar({ status, validUntil, usable, onAdd }: { status: SecretsStatus; validUntil?: string; usable: boolean; onAdd: () => void }) {
  const { tone, label } = openbaoState(status)
  const facts = [status.version && `Version ${status.version}`, status.secret_count !== null && secretCount(status.secret_count), `Mounted at ${status.mount}/`]
  return (
    <section aria-label="OpenBao" className="mb-4 flex flex-wrap items-center gap-x-4 gap-y-2.5 rounded-[14px] border border-line bg-surface px-4 py-3">
      <span className="hidden size-[34px] shrink-0 place-items-center rounded-[10px] bg-emerald/15 text-mint sm:grid">
        <Icon name="lock" />
      </span>
      <div className="min-w-0 flex-1 basis-52">
        <b className="block truncate text-[13.5px] font-semibold">OpenBao</b>
        <p className="mt-0.5 truncate text-[12px] text-faint">{status.configured ? facts.filter(Boolean).join(' · ') : 'Stores the secrets of this server'}</p>
      </div>
      <div className="flex flex-wrap items-center gap-2">
        <Pill tone={tone}>{label}</Pill>
        {usable && <StepUpBadge key={validUntil} validUntil={validUntil} />}
        <Button kind="primary" icon="plus" disabled={!usable} onClick={onAdd}>
          Add secret
        </Button>
      </div>
    </section>
  )
}

function references({ referenced_by: stacks }: Secret): string {
  if (stacks === null) return 'Unknown'
  return stacks.length > 0 ? stacks.join(', ') : 'No stack'
}

const columns = 'xl:grid-cols-[minmax(0,1.3fr)_minmax(0,1.3fr)_124px_minmax(0,.7fr)_168px]'

function SecretRow({ secret, onUpdate, onDelete }: { secret: Secret; onUpdate: () => void; onDelete: () => void }) {
  return (
    <li className={`grid grid-cols-1 items-center gap-x-4 gap-y-2 border-b border-line px-4 py-3 last:border-b-0 ${columns}`}>
      <b className="font-mono text-[12.5px] font-semibold [overflow-wrap:anywhere]">{secret.path}</b>
      <span className="flex flex-wrap gap-1.5">
        {secret.keys.map((key) => (
          <span key={key} className="max-w-full truncate rounded-md border border-line-strong bg-raised px-1.5 py-0.5 font-mono text-[11px] text-muted" title={key}>
            {key}
          </span>
        ))}
        {secret.keys.length === 0 && <span className="text-[12px] text-faint">The current version was deleted</span>}
      </span>
      <span className="text-[12px] text-faint">
        <span className="text-muted xl:block">Version {secret.version}</span>
        <span className="xl:hidden"> · </span>
        <time dateTime={secret.updated_at}>{dayAndTime(secret.updated_at)}</time>
      </span>
      <span className="truncate text-[12.5px] text-muted" title={references(secret)}>
        <span className="text-faint xl:sr-only">Used by: </span>
        {references(secret)}
      </span>
      <span className="flex gap-2 xl:justify-end">
        <Button aria-label={`Update ${secret.path}`} onClick={onUpdate}>
          Update
        </Button>
        <Button aria-label={`Delete ${secret.path}`} icon="trash" onClick={onDelete}>
          Delete
        </Button>
      </span>
    </li>
  )
}

function SecretsCard({ query, version, onUpdate, onDelete }: { query: string; version: number; onUpdate: (secret: Secret) => void; onDelete: (secret: Secret) => void }) {
  const { data, error } = useResource('/api/v1/admin/secrets', REFRESH_MS, version)
  const [filter, setFilter] = useState<Filter>('all')
  const secrets = data?.secrets ?? []
  const inFilter = (secret: Secret, value: Filter) => value === 'all' || secret.scope === value
  const shown = secrets.filter((secret) => inFilter(secret, filter) && matches(query, [secret.path, ...secret.keys, ...(secret.referenced_by ?? [])]))
  return (
    <Card
      title="Secrets"
      note="Names only, never values"
      actions={
        secrets.length > 0 && (
          <FilterButtons
            options={filters.map((option) => ({ ...option, count: secrets.filter((secret) => inFilter(secret, option.value)).length }))}
            value={filter}
            onChange={setFilter}
          />
        )
      }
    >
      {error && <ErrorLine>{error}</ErrorLine>}
      {!data && !error && <Empty>Loading secrets…</Empty>}
      {data && shown.length === 0 && <Empty>{secrets.length === 0 ? 'There are no secrets yet.' : 'Nothing matches the filter.'}</Empty>}
      {shown.length > 0 && (
        <div aria-hidden="true" className={`section-label hidden gap-x-4 border-b border-line px-4 py-2 xl:grid ${columns}`}>
          <span>Path</span>
          <span>Keys</span>
          <span>Version</span>
          <span>Used by</span>
          <span />
        </div>
      )}
      <ul>
        {shown.map((secret) => (
          <SecretRow key={secret.path} secret={secret} onUpdate={() => onUpdate(secret)} onDelete={() => onDelete(secret)} />
        ))}
      </ul>
    </Card>
  )
}

/** How many findings need attention. */
function PostureBadge({ scan }: { scan?: SecurityScan | null }) {
  if (!scan) return null
  const { critical, high } = scan.counts
  if (critical + high === 0) return null
  return (
    <Badge tone={critical > 0 ? 'fail' : 'warn'} detail="critical or high">
      {critical + high}
    </Badge>
  )
}

type Open = { kind: 'add' } | { kind: 'update' | 'delete'; secret: Secret }

export function SecurityPage({ query }: { query: string }) {
  // Changes whenever something here may have changed on the server.
  const [version, setVersion] = useState(0)
  const changed = () => setVersion((previous) => previous + 1)
  const { data: status, error } = useSecretsStatus(version)
  const posture = usePosture()
  const [requested, setTab] = useSearchParam('tab')
  const tab = requested === 'secrets' ? requested : 'posture'
  const { data: me } = useResource('/api/v1/me', undefined, version)
  const { request, run } = useStepUp()
  const [open, setOpen] = useState<Open>()
  const [failed, forgetFailure] = useStepUpFailed()
  const [result, setResult] = useState<string>()

  const show = (next: Open) => {
    forgetFailure()
    setResult(undefined)
    setOpen(next)
  }
  const finish = (text: string) => {
    setOpen(undefined)
    setResult(text)
    changed()
  }
  const usable = status !== undefined && secretsUsable(status)
  return (
    <>
      <PageHeader title="Security">Known vulnerabilities, the certificate, and the secrets of this server. Secrets stay in OpenBao: Nodekeep never shows a value.</PageHeader>
      {failed && <Notice tone="fail">Your identity was not confirmed, so secrets cannot be changed yet.</Notice>}
      <Tabs
        label="Parts of Security"
        tabs={[
          { value: 'posture', label: 'Posture', badge: <PostureBadge scan={posture.data?.last_scan} /> },
          { value: 'secrets', label: 'Secrets', badge: usable && <Badge tone="muted">{status.secret_count}</Badge> },
        ]}
        value={tab}
        onChange={(value) => setTab(value === 'secrets' ? value : undefined)}
      >
        {tab === 'secrets' ? (
          <>
            {result && <Notice tone="ok">{result}</Notice>}
            {error && <Notice tone="fail">{error}</Notice>}
            {status && <StatusBar status={status} validUntil={me?.step_up_valid_until} usable={usable} onAdd={() => show({ kind: 'add' })} />}
            {status && !status.configured && (
              <Notice tone="warn">
                Nodekeep does not know an OpenBao server. Start nodekeep-agent with <code className="font-mono text-ink">--openbao-addr</code> to manage secrets.
                The deployment guide explains how.
              </Notice>
            )}
            {status?.message && <Notice tone="warn">{status.message}</Notice>}
            {usable && <SecretsCard query={query} version={version} onUpdate={(secret) => show({ kind: 'update', secret })} onDelete={(secret) => show({ kind: 'delete', secret })} />}
          </>
        ) : (
          <PostureSection query={query} posture={posture} />
        )}
      </Tabs>

      {open && open.kind !== 'delete' && (
        <SecretDrawer
          secret={open.kind === 'update' ? open.secret : undefined}
          run={run}
          onClose={() => setOpen(undefined)}
          onSaved={(secret) => finish(`Saved ${secret.path} as version ${secret.version}.`)}
          onFailed={changed}
        />
      )}
      {open?.kind === 'delete' && (
        <DeleteSecretModal
          secret={open.secret}
          run={run}
          onClose={() => setOpen(undefined)}
          onDeleted={() => finish(`Deleted ${open.secret.path}.`)}
          onFailed={changed}
        />
      )}
      {request && <StepUpModal key={request.id} request={request} />}
    </>
  )
}
