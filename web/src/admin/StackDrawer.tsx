import { applyStack, type FieldDiff, type ServiceDiff } from '../api/client'
import { Drawer } from '../components/Drawer'
import { Button, Empty, ErrorLine, Notice, Pill } from '../components/ui'
import { useStartRun } from '../lib/actions'
import { shortSha, stackStatus } from '../lib/git'
import { useFinishedRuns } from '../lib/live'
import type { Tone } from '../lib/tones'
import { useResource } from '../lib/useResource'
import { RunProgress } from './RunView'

const fieldNames: Record<FieldDiff['field'], string> = {
  image: 'Image',
  ports: 'Ports',
  memory_limit: 'Memory limit',
  cpu_limit: 'CPU limit',
  env_keys: 'Variables',
}

const serviceStates: Record<ServiceDiff['state'], { tone: Tone; label: string }> = {
  in_sync: { tone: 'ok', label: 'In sync' },
  drifted: { tone: 'warn', label: 'Drifted' },
  missing: { tone: 'info', label: 'Will be created' },
  unexpected: { tone: 'fail', label: 'Will be removed' },
}

/** One side of a setting. Entries that the other side lacks stand out. */
function Values({ values, other, className }: { values: string[]; other: string[]; className: string }) {
  if (values.length === 0) return <span className="text-faint">Not set</span>
  return values.map((value) => (
    <span key={value} className={`block ${other.includes(value) ? '' : className}`}>
      {value}
    </span>
  ))
}

function ServiceTable({ diff }: { diff: ServiceDiff }) {
  const { tone, label } = serviceStates[diff.state]
  return (
    <section aria-label={`Service ${diff.service}`} className="mb-3.5 overflow-hidden rounded-xl border border-line bg-surface">
      <header className="flex items-center justify-between gap-2 border-b border-line px-3 py-2">
        <h3 className="truncate font-mono text-[12.5px] font-semibold">{diff.service}</h3>
        <Pill tone={tone}>{label}</Pill>
      </header>
      <table className="w-full table-fixed text-left text-xs">
        <thead>
          <tr className="border-b border-line text-[10.5px] text-faint uppercase [&>th]:px-3 [&>th]:py-1.5 [&>th]:font-semibold [&>th]:tracking-[0.06em]">
            <th scope="col" className="w-[26%]">Setting</th>
            <th scope="col">Live</th>
            <th scope="col">Desired (Git)</th>
          </tr>
        </thead>
        <tbody>
          {diff.fields.map(({ field, changed, live, desired }) => (
            <tr
              key={field}
              data-changed={changed}
              className={`border-b border-line align-top last:border-b-0 [&>*]:px-3 [&>*]:py-2 ${changed ? 'bg-amber/5' : 'text-muted'}`}
            >
              <th scope="row" className="font-medium">
                {fieldNames[field]}
                {changed && <span className="sr-only"> (changes)</span>}
              </th>
              <td className="font-mono [overflow-wrap:anywhere]">
                <Values values={live} other={desired} className="text-rose" />
              </td>
              <td className="font-mono [overflow-wrap:anywhere]">
                <Values values={desired} other={live} className="font-semibold text-mint" />
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </section>
  )
}

/** Shows what applying a stack would change, and applies it. */
export function StackDrawer({ name, title, onClose }: { name: string; title: string; onClose: () => void }) {
  const { data: diff, error } = useResource(`/api/v1/admin/stacks/${name}/diff`, undefined, useFinishedRuns())
  const { runId, failure, busy, start } = useStartRun()

  const drift = diff?.stack.drift
  const status = diff && stackStatus(diff.stack)
  // Without services, the definition is invalid and cannot be applied.
  const applicable = diff && diff.services.length > 0
  return (
    <Drawer
      title={title}
      subtitle={diff?.stack.path ?? name}
      status={status && <Pill tone={status.tone}>{status.label}</Pill>}
      onClose={onClose}
      footer={
        applicable && (
          <>
            <p className="min-w-0 flex-1 text-[12px] text-faint">
              {drift === 'in_sync' ? 'Nothing to change at' : 'Brings the containers to'} commit{' '}
              <span className="font-mono text-muted">{shortSha(diff.commit_sha)}</span>
            </p>
            <Button kind={drift === 'in_sync' ? 'secondary' : 'primary'} disabled={busy} onClick={() => void start(() => applyStack(name, diff.commit_sha))}>
              {busy ? 'Applying…' : drift === 'in_sync' ? 'Apply again' : 'Apply changes'}
            </Button>
          </>
        )
      }
    >
      {error && <ErrorLine>{error}</ErrorLine>}
      {failure && <Notice tone="fail">{failure}</Notice>}
      {runId && (
        <div className="mb-3.5">
          <RunProgress id={runId} />
        </div>
      )}
      {!diff && !error && <Empty>Comparing with the live containers…</Empty>}
      {diff?.stack.message && <Notice tone="fail">{diff.stack.message}</Notice>}
      {diff?.services.map((service) => <ServiceTable key={service.service} diff={service} />)}
      {applicable && (
        <p className="text-[12px] text-faint">
          Environment variables are compared by name. Nodekeep does not show their values, so it cannot tell whether one has changed.
        </p>
      )}
    </Drawer>
  )
}
