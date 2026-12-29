import { useState } from 'react'
import type { Secret, SecretRender } from '../api/client'
import { Button, Card, Disclosure, Empty, ErrorLine, FilterButtons, FilterField, LinkButton, Notice, Pill } from '../components/ui'
import { useAccount } from '../lib/account'
import { applicationOf, platformServices } from '../lib/containers'
import { matches } from '../lib/filter'
import { ago, count, dayAndTime } from '../lib/format'
import { stackPath } from '../lib/git'
import { useFinishedRuns } from '../lib/live'
import { openbaoState, renderVersions, secretsUsable, useSecretsStatus } from '../lib/secrets'
import { useStepUp, useStepUpFailed } from '../lib/stepUp'
import { useResource } from '../lib/useResource'
import { useStacks } from '../lib/useStacks'
import { DeleteSecretModal } from './DeleteSecretModal'
import { Page, Section } from './Page'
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

const modes: Record<SecretRender['render_mode'], { label: string; hint: string }> = {
  tmpfs: { label: 'tmpfs', hint: 'Written to memory when the stack is applied, never to disk' },
  env_file: { label: 'env_file', hint: 'A file of the host that an administrator maintains' },
  none: { label: 'none', hint: 'The stack gets no secrets' },
}

function KeyNames({ keys }: { keys: string[] }) {
  return (
    <span className="flex flex-wrap gap-1.5">
      {keys.map((key) => (
        <span key={key} className="max-w-full truncate rounded-md border border-line-strong bg-raised px-1.5 py-0.5 font-mono text-[11px] text-muted" title={key}>
          {key}
        </span>
      ))}
    </span>
  )
}

function RenderRow({ render, title, href }: { render: SecretRender; title: string; href: string }) {
  const managed = render.render_mode === 'tmpfs'
  return (
    <li aria-label={title} className="grid items-center gap-x-5 gap-y-2.5 border-b border-line/70 px-4 py-4 last:border-b-0 lg:grid-cols-[minmax(0,1fr)_minmax(0,1.2fr)_minmax(0,1.3fr)_auto] lg:px-5">
      <div className="flex min-w-0 flex-wrap items-center gap-x-2.5 gap-y-1">
        <b className="truncate text-[14px] font-semibold tracking-[-0.01em]">{title}</b>
        <span className="rounded-md border border-line-strong bg-raised px-1.5 py-0.5 font-mono text-[11px] text-muted" title={modes[render.render_mode].hint}>
          {modes[render.render_mode].label}
        </span>
      </div>
      <div className="flex min-w-0 flex-wrap items-center gap-x-2.5 gap-y-1">
        {managed ? (
          <>
            <Pill tone={render.drifted ? 'warn' : render.running_version === null ? 'muted' : 'ok'}>{renderVersions(render)}</Pill>
            {render.rendered_at && (
              <span className="text-[12px] whitespace-nowrap text-faint">
                Rendered <time dateTime={render.rendered_at}>{ago(render.rendered_at)}</time>
              </span>
            )}
          </>
        ) : (
          <span className="text-[12.5px] text-faint">Maintained on the host, outside Nodekeep</span>
        )}
      </div>
      <div className="min-w-0">
        <KeyNames keys={render.secret_keys} />
        {render.message && <p className="text-[12.5px] text-rose [overflow-wrap:anywhere]">{render.message}</p>}
      </div>
      <div className="flex lg:justify-end">
        {render.drifted && (
          <LinkButton kind="primary" href={href} aria-label={`Review and apply ${title}`}>
            Review &amp; apply
          </LinkButton>
        )}
      </div>
    </li>
  )
}

/** How each stack gets its secrets, and whether its containers run with the versions that OpenBao holds. */
function Rendering({ renders }: { renders: SecretRender[] }) {
  const { launcher } = useAccount()
  const { data } = useStacks()
  const title = (stack: string) => applicationOf(stack, launcher)?.name ?? platformServices.find(({ id }) => id === stack)?.name ?? stack
  const href = (stack: string) => stackPath(stack, data?.stacks.find(({ name }) => name === stack)?.scope)
  const used = renders.filter((render) => render.render_mode !== 'none')
  const unused = renders.filter((render) => render.render_mode === 'none')
  const drifted = used.filter((render) => render.drifted).length
  // After a restart of the host, or with a secrets.yaml that cannot be used, nobody knows what the containers run with.
  const managed = used.filter((render) => render.render_mode === 'tmpfs')
  const unknown = managed.filter((render) => !render.drifted && (render.running_version === null || render.saved_version === null || render.message !== '')).length
  const note = () => {
    if (drifted > 0) return `${count(drifted, 'stack')} ${drifted === 1 ? 'runs' : 'run'} with an older version`
    if (unknown > 0) return `The running version of ${count(unknown, 'stack')} is not known`
    return managed.length > 0 ? 'Every stack runs with the saved versions' : undefined
  }
  if (renders.length === 0) return null
  return (
    <Section title="Rendering" note={note()}>
      {used.length > 0 && (
        <ul aria-label="Secrets of the stacks" className="rounded-xl border border-line bg-surface">
          {used.map((render) => (
            <RenderRow key={render.stack} render={render} title={title(render.stack)} href={href(render.stack)} />
          ))}
        </ul>
      )}
      {unused.length > 0 && (
        <div className="mt-3">
          <Disclosure title="Stacks without secrets" summary={count(unused.length, 'stack')} tone="muted">
            <p className="px-4 py-3 text-[12.5px] text-muted [overflow-wrap:anywhere] lg:px-5">{unused.map((render) => title(render.stack)).join(', ')}</p>
          </Disclosure>
        </div>
      )}
    </Section>
  )
}

function references({ referenced_by: stacks }: Secret): string {
  if (stacks === null) return 'Unknown'
  return stacks.length > 0 ? stacks.join(', ') : 'No stack'
}

const columns = 'xl:grid-cols-[minmax(0,1.3fr)_minmax(0,1.3fr)_124px_minmax(0,.7fr)_184px]'

function SecretRow({ secret, onUpdate, onDelete }: { secret: Secret; onUpdate: () => void; onDelete: () => void }) {
  return (
    <li className={`grid grid-cols-1 items-center gap-x-4 gap-y-2 border-b border-line/70 px-4 py-3.5 last:border-b-0 lg:px-5 ${columns}`}>
      <b className="font-mono text-[12.5px] font-semibold [overflow-wrap:anywhere]">{secret.path}</b>
      {secret.keys.length > 0 ? <KeyNames keys={secret.keys} /> : <span className="text-[12px] text-faint">The current version was deleted</span>}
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

function SecretsCard({ secrets, query, onUpdate, onDelete }: { secrets: Secret[]; query: string; onUpdate: (secret: Secret) => void; onDelete: (secret: Secret) => void }) {
  const [filter, setFilter] = useState<Filter>('all')
  const inFilter = (secret: Secret, value: Filter) => value === 'all' || secret.scope === value
  const shown = secrets.filter((secret) => inFilter(secret, filter) && matches(query, [secret.path, ...secret.keys, ...(secret.referenced_by ?? [])]))
  return (
    <Card
      title="Stored secrets"
      note="Names only, never values"
      actions={
        secrets.length > 0 && (
          <FilterButtons
            label="Filter secrets by scope"
            options={filters.map((option) => ({ ...option, count: secrets.filter((secret) => inFilter(secret, option.value)).length }))}
            value={filter}
            onChange={setFilter}
          />
        )
      }
    >
      {shown.length === 0 && <Empty>{secrets.length === 0 ? 'There are no secrets yet.' : 'Nothing matches the filter.'}</Empty>}
      {shown.length > 0 && (
        <div aria-hidden="true" className={`section-label hidden gap-x-4 border-b border-line/70 px-5 py-2 xl:grid ${columns}`}>
          <span>Path</span>
          <span>Keys</span>
          <span>Version</span>
          <span>Used by</span>
          <span />
        </div>
      )}
      <ul aria-label="Stored secrets">
        {shown.map((secret) => (
          <SecretRow key={secret.path} secret={secret} onUpdate={() => onUpdate(secret)} onDelete={() => onDelete(secret)} />
        ))}
      </ul>
    </Card>
  )
}

type Open = { kind: 'add' } | { kind: 'update' | 'delete'; secret: Secret }

interface ContentProps {
  /** Changes whenever the secrets may have changed on the server. */
  version: string
  mount: string
  query: string
  onUpdate: (secret: Secret) => void
  onDelete: (secret: Secret) => void
}

/** What OpenBao holds and how the stacks get it. Only asked for while OpenBao gives access. */
function Content({ version, mount, query, onUpdate, onDelete }: ContentProps) {
  const { data, error } = useResource('/api/v1/admin/secrets', REFRESH_MS, version)
  return (
    <>
      {error && <ErrorLine>{error}</ErrorLine>}
      {!data && !error && <Empty>Loading secrets…</Empty>}
      {data && (
        <>
          <Rendering renders={data.renders} />
          <Section title="OpenBao" note={`Mounted at ${mount}/`}>
            <SecretsCard secrets={data.secrets} query={query} onUpdate={onUpdate} onDelete={onDelete} />
          </Section>
        </>
      )}
    </>
  )
}

/**
 * The secrets in OpenBao and how each stack gets them. Nodekeep shows the names
 * of the keys and the versions, and never a value.
 */
export function SecretsPage() {
  // Changes whenever something here may have changed on the server.
  const [changes, setChanges] = useState(0)
  const changed = () => setChanges((previous) => previous + 1)
  // An apply writes the secrets again, which ends a drift.
  const version = `${changes} ${useFinishedRuns('stack.apply', 'image.update')}`
  const { data: status, error } = useSecretsStatus(version)
  const usable = status !== undefined && secretsUsable(status)
  const { data: me } = useResource('/api/v1/me', undefined, version)
  const { request, run } = useStepUp()
  const [open, setOpen] = useState<Open>()
  const [failed, forgetFailure] = useStepUpFailed()
  const [result, setResult] = useState<string>()
  const [query, setQuery] = useState('')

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
  const state = status && openbaoState(status)
  return (
    <Page
      title="Secrets"
      meta={
        <>
          {state && (
            <Pill tone={state.tone} icon="lock">
              {state.label}
              {status.version && state.tone === 'ok' && ` · ${status.version}`}
            </Pill>
          )}
          {usable && <StepUpBadge validUntil={me?.step_up_valid_until} />}
        </>
      }
      actions={
        <>
          {usable && <FilterField placeholder="Filter secrets…" value={query} onChange={setQuery} />}
          <Button kind="primary" icon="plus" disabled={!usable} onClick={() => show({ kind: 'add' })}>
            Add secret
          </Button>
        </>
      }
    >
      {failed && <Notice tone="fail">Your identity was not confirmed, so secrets cannot be changed yet.</Notice>}
      {result && <Notice tone="ok">{result}</Notice>}
      {error && <Notice tone="fail">{error}</Notice>}
      {!status && !error && <Empty>Loading secrets…</Empty>}
      {status && !status.configured && (
        <Notice tone="warn">
          Nodekeep does not know an OpenBao server. Start nodekeep-agent with <code className="font-mono text-ink">--openbao-addr</code> to manage secrets. The
          deployment guide explains how.
        </Notice>
      )}
      {status?.message && <Notice tone="warn">{status.message}</Notice>}
      {usable && (
        <Content
          version={version}
          mount={status.mount}
          query={query.trim().toLowerCase()}
          onUpdate={(secret) => show({ kind: 'update', secret })}
          onDelete={(secret) => show({ kind: 'delete', secret })}
        />
      )}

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
        <DeleteSecretModal secret={open.secret} run={run} onClose={() => setOpen(undefined)} onDeleted={() => finish(`Deleted ${open.secret.path}.`)} onFailed={changed} />
      )}
      {request && <StepUpModal key={request.id} request={request} />}
    </Page>
  )
}
