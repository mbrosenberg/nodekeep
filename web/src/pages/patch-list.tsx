import { type ReactNode, useCallback, useMemo } from 'react'
import { type ListVulnerabilitiesResponse, type Patch, Reach } from '../gen/nodekeep/v1/security_pb'
import { Actions, ChangeButton, Slot } from '../ui/action'
import { count } from '../ui/format'
import { Icon } from '../ui/icons'
import { Facts as FactGrid, Line } from '../ui/parts'
import { type Column, Table } from '../ui/table'
import { PatchButton } from './patch-button'
import { indexOf, versionsOf } from './patches'
import { VersionNote } from './release-notes'
import { RiskMark } from './risk'
import { closing } from './risk-steps'
import { SecurityPage } from './security'
import { type Facts, nothing, wordsOf } from './security-filter'
import { CveLink, PlaceLink } from './security-links'
import { Filtered } from './security-list'
import { SeverityBar } from './severity'
import { severities, totalOf } from './severity-names'

/** Says for example "6 patches. They close 8 of 10 CVEs." */
function textOf({ patches, totals }: ListVulnerabilitiesResponse) {
  const all = closing(patches).length
  const { vulnerabilities = 0, fixable = 0 } = totals ?? {}
  if (all === 0) return vulnerabilities > 0 ? 'No CVE has a patch yet. Nodekeep looks every day.' : 'There is nothing to close.'
  return `${count(all, 'patch', 'patches')}. ${all === 1 ? 'It closes' : 'They close'} ${fixable === vulnerabilities ? (fixable === 1 ? 'the only CVE' : `all ${fixable} CVEs`) : `${fixable} of ${count(vulnerabilities, 'CVE')}`}.`
}

export function PatchesPage() {
  return (
    <SecurityPage tab="Patches" textOf={textOf}>
      {(data) => <Patches data={data} />}
    </SecurityPage>
  )
}

/** Each patch is a row of its own. */
const same = (patches: Patch[]) => patches
const keyOf = ({ id }: Patch) => id

/** The button for the patches that somebody has chosen. */
function ApplyChosen({ patches }: { patches: Patch[] }) {
  const ids = patches.map(keyOf)
  return <ChangeButton word={`Apply ${ids.length} ${ids.length === 1 ? 'patch' : 'patches'}`} subject="of your choice" change={{ case: 'applyPatches', value: { patchIds: ids } }} />
}

function Patches({ data }: { data: ListVulnerabilitiesResponse }) {
  const { targets } = useMemo(() => indexOf(data), [data])
  const factsOf = useCallback(
    (patch: Patch): Facts => {
      const target = targets.get(patch.target)
      return {
        targets: target ? [target] : [],
        severities: severities.flatMap(([kind, severity]) => (patch[kind] > 0 ? [severity] : [])),
        words: wordsOf(patch.title, patch.target, target?.title),
      }
    },
    [targets],
  )
  const only = useMemo(
    () => ({
      attacked: (patch: Patch) => patch.exploited,
      internet: (patch: Patch) => targets.get(patch.target)?.reach === Reach.INTERNET,
      newer: (patch: Patch) => totalOf(patch) === 0,
    }),
    [targets],
  )
  const columns: Column<Patch>[] = [
    {
      title: 'Patch',
      width: 400,
      cell: (patch) => (
        <>
          <span className="type-name wrap-anywhere">{patch.title}</span> <span className="type-mono text-bone-3 ml-1.5 wrap-anywhere">{versionsOf(patch)}</span>
        </>
      ),
    },
    {
      title: 'Where',
      stack: 'line',
      width: 180,
      cell: (patch) => {
        const target = targets.get(patch.target)
        return target && <PlaceLink target={target} />
      },
    },
    { title: 'Risk before and after', width: 190, cell: (patch) => <Effect patch={patch} /> },
    { title: 'Closes', rank: 3, width: 130, cell: (patch) => <SeverityBar numbers={patch} /> },
    {
      title: '',
      width: 120,
      cell: (patch) => (
        <Actions>
          <PatchButton patch={patch} />
        </Actions>
      ),
    },
  ]
  return (
    <Filtered items={data.patches} targets={data.targets} factsOf={factsOf} rowsOf={same} rowKey={keyOf} none="All patches" only={only} search="Package, image or app" actionsFor={(patches) => <ApplyChosen patches={patches} />}>
      {(rows, choice) => {
        const [close, newer] = [closing(rows), rows.filter((patch) => totalOf(patch) === 0)]
        return (
          <Table
            label="Patches"
            compact
            groups={[
              { key: 'close', title: '', rows: close },
              { key: 'newer', title: 'Only newer, closes nothing', rows: newer },
            ].filter(({ rows }) => rows.length > 0)}
            // Whoever applies one that is in doubt has to read why first.
            choice={{ ...choice, label: ({ title }) => title, can: (patch) => !patch.doubt }}
            detail={{ of: (patch) => <Detail patch={patch} data={data} />, label: ({ title }) => title }}
            rowKey={keyOf}
            empty={data.patches.length > 0 ? nothing : 'Everything is up to date.'}
            columns={columns}
          />
        )
      }}
    </Filtered>
  )
}

/** What a patch does to the risk of what it changes. */
function Effect({ patch }: { patch: Patch }) {
  return (
    <span className="flex flex-wrap items-baseline gap-x-3">
      {totalOf(patch) > 0 && (
        <span className="flex items-center gap-2">
          <RiskMark bare risk={patch.risk} />
          <Icon name="arrow" size={12} className="text-bone-3" />
          <RiskMark bare risk={patch.remainingRisk} />
        </span>
      )}
      {patch.doubt ? <Line mark="wrong">It may be from somebody else</Line> : patch.major && <span className="type-small text-bone-2">A new first number</span>}
    </span>
  )
}

/** What belongs together for a patch: what it closes, and what to think of. */
function Detail({ patch, data }: { patch: Patch; data: ListVulnerabilitiesResponse }) {
  const closes = new Map(data.vulnerabilities.filter((item) => item.patchId === patch.id).map(({ id, title }) => [id, title]))
  const facts: [string, ReactNode][] = [
    [
      'Closes',
      closes.size > 0 ? (
        <ul className="flex flex-col gap-1">
          {[...closes].map(([id, title]) => (
            <li key={id}>
              <CveLink id={id} /> <span className="text-bone-2 ml-1.5">{title}</span>
            </li>
          ))}
        </ul>
      ) : (
        'Nothing. It is only newer.'
      ),
    ],
  ]
  if (patch.doubt) facts.unshift(['In doubt', patch.doubt])
  else if (patch.major || patch.notesUrl) facts.push(['To know', <VersionNote patch={patch} />])
  return (
    <>
      <FactGrid facts={facts} />
      {patch.doubt && (
        <Slot className="flex gap-2">
          <PatchButton explained patch={patch} />
        </Slot>
      )}
    </>
  )
}
