import type { ReactNode } from 'react'
import type { ListVulnerabilitiesResponse } from '../gen/nodekeep/v1/security_pb'
import { ChangeButton } from '../ui/action'
import { Empty, EntryPage, Load, Note } from '../ui/parts'
import { PatchButton, ScanButton } from './patch-button'
import { harmless } from './patches'
import { RestartNote } from './restart-note'
import { closing } from './risk-steps'
import { useSecurityFilter } from './use-security-filter'
import { useSecurity } from './vulnerabilities'

/** What all pages about security have in common. */
export function SecurityFrame({ tab, text, actions, children }: { tab: string; text?: string; actions: ReactNode; children: ReactNode }) {
  const { data } = useSecurity()
  const { where } = useSecurityFilter()
  return (
    // The place stays the same from one list to the next. Open rules are advice, so nothing counts them here.
    <EntryPage entry="security" tab={tab} text={text} actions={actions} search={{ where }} counts={{ Patches: data && closing(data.patches).length, CVEs: data?.totals?.vulnerabilities }}>
      {children}
    </EntryPage>
  )
}

const scan = { case: 'scan', value: {} } as const

interface SecurityPageProps {
  tab: string
  /** Says how it is, in a sentence or two. */
  textOf: (data: ListVulnerabilitiesResponse) => string
  children: (data: ListVulnerabilitiesResponse) => ReactNode
}

/** A page about what the last scan has found. */
export function SecurityPage({ tab, textOf, children }: SecurityPageProps) {
  const security = useSecurity()
  const { data } = security
  const isScanned = data?.scanTime !== undefined
  const failed = data?.targets.filter((target) => target.problem) ?? []
  const all = harmless(data?.patches ?? [])
  const [only, ...others] = all
  return (
    <SecurityFrame
      tab={tab}
      text={data && isScanned ? textOf(data) : undefined}
      actions={
        isScanned && (
          <>
            <ChangeButton word="Scan" subject="everything" change={scan} />
            {only && (
              <span data-takes className="contents">
                {others.length > 0 ? <ChangeButton word="Apply all patches" subject="everywhere" change={{ case: 'applyPatches', value: { patchIds: all.map(({ id }) => id) } }} /> : <PatchButton patch={only} />}
              </span>
            )}
          </>
        )
      }
    >
      {failed.map((target) => (
        <Note key={target.id} mark="look" title={`${target.image || target.title} could not be scanned`} action={<ScanButton target={target} />}>
          {target.problem}
        </Note>
      ))}
      <RestartNote />
      <Load from={security}>
        {(data) => (data.scanTime ? children(data) : <Empty action={<ChangeButton word="Scan" subject="everything" kind="filled" change={scan} />}>Nobody has looked for vulnerabilities yet. A scan looks at the node and at each image, and changes nothing.</Empty>)}
      </Load>
    </SecurityFrame>
  )
}
