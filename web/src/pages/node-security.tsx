import { useMemo } from 'react'
import { SubjectKind } from '../gen/nodekeep/v1/change_pb'
import type { ListVulnerabilitiesResponse, Patch, ScanTarget } from '../gen/nodekeep/v1/security_pb'
import { Actions, ButtonLink } from '../ui/action'
import { count, when } from '../ui/format'
import { Ledger } from '../ui/ledger'
import { Empty, Load, Note, Section } from '../ui/parts'
import { type Column, Table } from '../ui/table'
import { CveDetail } from './cve-detail'
import { Attack, CveName, PatchName, Severeness } from './cve-list'
import { HardeningLine } from './hardening-line'
import { NodeFrame } from './node-frame'
import { PatchAll, PatchButton, ScanButton } from './patch-button'
import { PatchDetail, PatchEffect, PatchTitle } from './patch-list'
import { harmless } from './patches'
import { nodeTarget } from './place-link'
import { RiskMark } from './risk'
import { closing } from './risk-steps'
import { type Cve, cvesOf } from './security-groups'
import { AcceptLink } from './security-links'
import { SeverityBar } from './severity'
import { useHardening, useSecurity } from './vulnerabilities'

/** What a scan has found in the packages of the node, and how well the node keeps the rules. */
export function NodeSecurityPage() {
  return (
    <NodeFrame tab="Security">
      <Load from={useSecurity()}>{(data) => <Found data={data} target={data.targets.find(({ id }) => id === nodeTarget)} />}</Load>
      <Hardening />
    </NodeFrame>
  )
}

function Found({ data, target }: { data: ListVulnerabilitiesResponse; target?: ScanTarget }) {
  const cves = useMemo(() => cvesOf(data.vulnerabilities.filter((item) => item.target === nodeTarget), new Map(data.patches.map((patch) => [patch.id, patch]))), [data])
  const patches = closing(data.patches.filter((patch) => patch.target === nodeTarget))
  const problem = target?.problem && (
    <Note mark="look" title="It could not be scanned" action={<ScanButton target={target} />}>
      {target.problem}
    </Note>
  )
  // Nobody knows what it has, so a number would be wrong.
  if (!target?.scanTime) return problem || <Empty action={target && <ScanButton target={target} />}>Start a scan to see what it has.</Empty>
  return (
    <>
      {problem}
      <Section title="Patches" note={patches.length > 0 && <span className="max-md:hidden">{`From Debian, for ${count(patches.length, 'package')}`}</span>} actions={harmless(patches).length > 1 && <PatchAll subject="of the node" patches={patches} />}>
        <Table
          label="Patches"
          compact
          columns={patchColumns}
          rows={patches}
          rowKey={({ id }) => id}
          empty={cves.length > 0 ? 'No CVE has a patch yet. Nodekeep looks every day.' : 'There is nothing to close.'}
          detail={{ of: (patch) => <PatchDetail patch={patch} data={data} />, label: ({ title }) => title }}
        />
      </Section>
      <Section title="CVEs" note={`Scanned ${when(target.scanTime)}, in ${count(target.packages, 'package')}`} actions={cves.length > 0 && <ButtonLink word="Show all" label="Show the CVEs of everything" to="/security/cves" />}>
        <Table label="CVEs" compact columns={cveColumns} rows={cves} rowKey={({ id }) => id} empty="No vulnerability is known." detail={{ of: (row) => <CveDetail id={row.id} data={data} row={row} />, label: ({ id }) => id }} />
      </Section>
    </>
  )
}

const patchColumns: Column<Patch>[] = [
  {
    title: 'Patch',
    width: 540,
    cell: (patch) => <PatchTitle patch={patch} />,
  },
  { title: 'Risk before and after', width: 210, cell: (patch) => <PatchEffect patch={patch} /> },
  { title: 'Closes', rank: 3, width: 200, cell: (patch) => <SeverityBar numbers={patch} /> },
  {
    title: '',
    width: 140,
    cell: (patch) => (
      <Actions>
        <PatchButton patch={patch} />
      </Actions>
    ),
  },
]

const cveColumns: Column<Cve>[] = [
  {
    title: 'CVE',
    width: 440,
    cell: ({ worst }) => <CveName item={worst} />,
  },
  { title: 'Risk', stack: 'side', width: 60, cell: ({ worst }) => <RiskMark bare risk={worst.risk} /> },
  { title: 'Severity', width: 120, cell: ({ worst }) => <Severeness item={worst} /> },
  { title: 'Attack', rank: 3, width: 150, cell: ({ worst }) => <Attack item={worst} /> },
  { title: 'Patch', rank: 2, width: 190, cell: ({ patches }) => <PatchName patches={patches} /> },
  {
    title: '',
    width: 120,
    // The patches are above, each with its button.
    cell: ({ id, patches }) => patches.length === 0 && <Actions about={{ kind: SubjectKind.VULNERABILITY, name: id }}><AcceptLink ids={[id]} targets={[nodeTarget]} /></Actions>,
  },
]

function Hardening() {
  const { data: hardening } = useHardening()
  return (
    hardening && (
      <Section title="Hardening">
        <Ledger label="Hardening">
          <HardeningLine hardening={hardening} />
        </Ledger>
      </Section>
    )
  )
}
