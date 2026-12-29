import { applyFirewall, type Firewall, type FirewallChange, type FirewallRule } from '../api/client'
import { Icon } from '../components/Icon'
import { Cell, Row, Table, type Column } from '../components/Table'
import { Button, Card, Disclosure, Empty, Notice, Pill } from '../components/ui'
import { useProtectedJob } from '../lib/actions'
import type { Status } from '../lib/containers'
import { capitalize, count } from '../lib/format'
import { shortSha } from '../lib/git'
import { useFirewall } from '../lib/maintenance'
import { useStepUpFailed } from '../lib/stepUp'
import { JobProgress } from './JobProgress'
import { Page } from './Page'
import { StepUpBadge } from './StepUpBadge'
import { StepUpModal } from './StepUpModal'

const syncStates: Record<Firewall['sync_state'], Status> = {
  synced: { tone: 'ok', label: 'In sync with Git' },
  pending: { tone: 'warn', label: 'Changes pending' },
  drifted: { tone: 'warn', label: 'Drifted from Git' },
  unmanaged: { tone: 'muted', label: 'Not managed in Git' },
  unknown: { tone: 'muted', label: 'Cannot be compared' },
}

/** The port and protocol of a rule, such as 443/tcp. Without a protocol, it stands for both. */
function portOf({ port, proto }: FirewallRule): string {
  return `${port || 'any'}/${proto || 'tcp+udp'}`
}

function actionOf({ action, direction }: FirewallRule): string {
  const verb = action ? capitalize(action) : 'Rule'
  return direction ? `${verb} ${direction}` : verb
}

function sourceOf({ source, interface: device }: FirewallRule): string {
  return `${source || 'Any'}${device ? ` on ${device}` : ''}`
}

/** What tells two rules apart. The comment does not. */
function ruleKey(rule: FirewallRule): string {
  return [rule.port, rule.proto, rule.direction, rule.source, rule.action, rule.interface].join(' ')
}

const policyNames = { set_default_incoming: 'incoming', set_default_outgoing: 'outgoing' } as const

function describeChange(change: FirewallChange): { sign: '+' | '−' | '~'; text: string; detail?: string } {
  const { kind, rule, policy } = change
  switch (kind) {
    case 'add_rule':
      return { sign: '+', text: rule ? `${actionOf(rule)} ${portOf(rule)} from ${sourceOf(rule).toLowerCase()}` : 'Add a rule', detail: rule?.comment }
    case 'remove_rule':
      // A rule that Nodekeep cannot take apart has only the text that the firewall shows.
      return { sign: '−', text: rule ? (rule.port ? `${actionOf(rule)} ${portOf(rule)} from ${sourceOf(rule).toLowerCase()}` : rule.spec) : 'Remove a rule', detail: rule?.comment }
    case 'enable':
      return { sign: '~', text: 'Turn the firewall on' }
    default:
      return { sign: '~', text: `Set the default for ${policyNames[kind]} connections to ${policy ?? 'unknown'}` }
  }
}

const changeColors = { '+': 'bg-emerald/8 text-mint', '−': 'bg-red/7 text-rose', '~': 'bg-amber/7 text-gold' }
const changeNames = { '+': 'Add', '−': 'Remove', '~': 'Change' }

function Changes({ changes }: { changes: FirewallChange[] }) {
  return (
    <ol aria-label="Pending changes" className="font-mono text-[12.5px]">
      {changes.map((change, index) => {
        const { sign, text, detail } = describeChange(change)
        return (
          <li key={index} className={`flex flex-wrap items-baseline gap-x-3 gap-y-0.5 border-b border-line/50 px-4 py-2.5 last:border-b-0 lg:px-5 ${changeColors[sign]}`}>
            <span aria-hidden="true" className="w-3 shrink-0 text-center">
              {sign}
            </span>
            <span className="sr-only">{changeNames[sign]}: </span>
            <span className="min-w-0 flex-1 [overflow-wrap:anywhere]">{text}</span>
            {detail && <span className="font-sans text-[12px] text-muted">{detail}</span>}
          </li>
        )
      })}
    </ol>
  )
}

// The status needs room for its longest text on one line, also next to the sidebar of a small laptop.
const columns: Column[] = [
  { title: 'Port / protocol', width: 'w-[16%]' },
  { title: 'Action', width: 'w-[13%]' },
  { title: 'Source', width: 'w-[19%]' },
  { title: 'Note' },
  { title: 'Status', width: 'w-[32%]', right: true },
]

function RuleRow({ rule, status, icon }: { rule: FirewallRule; status: Status; icon?: 'lock' }) {
  return (
    <Row>
      <Cell label="Port / protocol" place="title">
        <b className="font-mono text-[13px] font-semibold">{portOf(rule)}</b>
      </Cell>
      <Cell label="Action">
        <span className="text-[13px] text-slate-200">{actionOf(rule)}</span>
      </Cell>
      <Cell label="Source">
        <span className="font-mono text-[12.5px] text-muted [overflow-wrap:anywhere]">{sourceOf(rule)}</span>
      </Cell>
      <Cell label="Note" place="wide">
        <span className="text-[13px] [overflow-wrap:anywhere]">{rule.comment || '–'}</span>
      </Cell>
      <Cell label="Status" place="status">
        <div className="lg:text-right">
          <Pill tone={status.tone} icon={icon}>
            {status.label}
          </Pill>
        </div>
      </Cell>
    </Row>
  )
}

/**
 * The firewall of the host next to firewall.yaml in the configuration
 * repository: what differs, and the apply of the file after a step-up. Rules
 * are changed with a commit, so the page has nothing to edit them with.
 */
export function FirewallPage() {
  const { data: firewall, error } = useFirewall()
  const job = useProtectedJob('firewall.apply')
  const [failed, forgetFailure] = useStepUpFailed()
  const usable = firewall !== undefined && firewall.status !== 'unavailable'
  const state = firewall && syncStates[firewall.sync_state]
  const changes = firewall?.changes ?? []
  const removed = new Set(changes.flatMap(({ kind, rule }) => (kind === 'remove_rule' && rule ? [ruleKey(rule)] : [])))
  const added = changes.flatMap(({ kind, rule }) => (kind === 'add_rule' && rule ? [rule] : []))
  const managed = firewall?.rules.filter((rule) => rule.managed) ?? []
  const foreign = firewall?.rules.filter((rule) => !rule.managed) ?? []
  const protectedRules = managed.filter((rule) => rule.protected)
  const inGit = firewall?.desired !== null && firewall?.desired !== undefined

  const statusOf = (rule: FirewallRule): Status => {
    if (rule.protected) return { tone: 'ok', label: 'Protected' }
    if (removed.has(ruleKey(rule))) return { tone: 'warn', label: 'Not in Git · will be removed' }
    return inGit ? { tone: 'ok', label: 'Synced' } : { tone: 'muted', label: 'Not managed' }
  }
  return (
    <Page
      title="Firewall"
      meta={
        usable && (
          <>
            {!firewall.enabled && <Pill tone="fail">Firewall is off</Pill>}
            {firewall.default_incoming && (
              <Pill tone="muted" icon="arrow">
                Incoming: {capitalize(firewall.default_incoming)}
              </Pill>
            )}
            {firewall.default_outgoing && (
              <Pill tone="muted" icon="arrow">
                Outgoing: {capitalize(firewall.default_outgoing)}
              </Pill>
            )}
            {inGit && (
              <Pill tone="muted" icon="git">
                Git-managed · firewall.yaml
              </Pill>
            )}
            {state && state.tone !== 'ok' && <Pill tone={state.tone}>{state.label}</Pill>}
            <StepUpBadge validUntil={job.validUntil} />
          </>
        )
      }
    >
      {failed && <Notice tone="fail">Your identity was not confirmed, so the firewall was not changed.</Notice>}
      {error && <Notice tone="fail">{error}</Notice>}
      {!firewall && !error && <Empty>Loading the firewall…</Empty>}
      {firewall?.message && <Notice tone="warn">{firewall.message}</Notice>}
      {firewall?.status === 'unavailable' && !firewall.message && (
        <Notice tone="warn">The host agent has no access to the firewall. The installation guide explains how to permit it.</Notice>
      )}
      {usable && (
        <>
          {protectedRules.length > 0 && (
            <p role="note" aria-label="SSH lockout protection" className="mb-4 flex items-center gap-3 rounded-xl border border-emerald/25 bg-linear-to-r from-emerald/9 to-emerald/3 px-4 py-3 text-[13.5px] text-slate-300">
              <Icon name="security" className="size-4 shrink-0 text-mint" />
              <span className="min-w-0">
                <b className="font-semibold text-ink">SSH lockout protection active</b> — Nodekeep never removes{' '}
                <code className="font-mono text-[12.5px] text-mint">{protectedRules.map(portOf).join(', ')}</code>, never adds a rule that blocks SSH
                {firewall.ssh_ports.length > 0 && ` on port ${firewall.ssh_ports.join(', ')}`}, and never turns the firewall off.
              </span>
            </p>
          )}
          {firewall.desired_message && <Notice tone="warn">{firewall.desired_message}</Notice>}
          {firewall.sync_state === 'unmanaged' && !firewall.desired_message && (
            <Notice tone="warn">
              The configuration repository has no <code className="font-mono text-ink">firewall.yaml</code>. Add one to review and apply rules from here.
            </Notice>
          )}
          <div className="mb-4 empty:hidden">
            <JobProgress job={job} />
          </div>
          {changes.length > 0 && (
            <div className="mb-4">
              <Card
                title="Pending changes"
                note={`What an apply of firewall.yaml at ${shortSha(firewall.commit_sha) || 'the current commit'} would do, in this order`}
                actions={
                  <Button
                    kind="primary"
                    icon="lock"
                    disabled={job.busy || firewall.desired_message !== ''}
                    onClick={() => {
                      forgetFailure()
                      void job.start(() => applyFirewall(firewall.commit_sha))
                    }}
                  >
                    {job.busy ? 'Applying…' : `Apply ${count(changes.length, 'change')}`}
                  </Button>
                }
              >
                <Changes changes={changes} />
              </Card>
            </div>
          )}
          <Card title="Rules" note={`${count(managed.length, 'rule')} on the host${added.length > 0 ? `, ${added.length} pending in Git` : ''}`}>
            {managed.length + added.length === 0 ? (
              <Empty>The firewall has no rules.</Empty>
            ) : (
              <Table label="Firewall rules" columns={columns}>
                {managed.map((rule, index) => (
                  <RuleRow key={`${index} ${rule.spec}`} rule={rule} status={statusOf(rule)} icon={rule.protected ? 'lock' : undefined} />
                ))}
                {added.map((rule) => (
                  <RuleRow key={`pending ${ruleKey(rule)}`} rule={rule} status={{ tone: 'warn', label: 'Pending in Git' }} />
                ))}
              </Table>
            )}
          </Card>
          {foreign.length > 0 && (
            <div className="mt-4">
              <Disclosure title="Rules that Nodekeep leaves alone" summary={`${count(foreign.length, 'rule')} in a form that it does not manage`} tone="muted">
                <ul className="px-4 py-2 lg:px-5">
                  {foreign.map((rule, index) => (
                    <li key={index} className="py-1.5 font-mono text-[12.5px] text-muted [overflow-wrap:anywhere]">
                      {rule.spec}
                    </li>
                  ))}
                </ul>
              </Disclosure>
            </div>
          )}
        </>
      )}
      {job.request && <StepUpModal key={job.request.id} request={job.request} />}
    </Page>
  )
}
