import { Link, useSearch } from '@tanstack/react-router'
import { HardeningState } from '../gen/nodekeep/v1/hardening_pb'
import { ServiceState, ServiceVerdict } from '../gen/nodekeep/v1/node_pb'
import { type ListVulnerabilitiesResponse, type ScanTarget, TargetKind } from '../gen/nodekeep/v1/security_pb'
import { Actions, Button, ButtonLink, ChangeButton, Filters } from '../ui/action'
import { count, listOf, when } from '../ui/format'
import { Icon } from '../ui/icons'
import { Ledger, type LedgerLine } from '../ui/ledger'
import { Literals } from '../ui/literals'
import { Empty, LongName, Section } from '../ui/parts'
import { StepChart } from '../ui/step-chart'
import { Table } from '../ui/table'
import { FoldLine, NameLink } from '../ui/table-parts'
import { TreeMap } from '../ui/tree-map'
import { useShow } from '../ui/way-back'
import { canFix, containerRule, holding, isOpen } from './hardening-filter'
import { PlaceAction } from './patch-button'
import { acceptedText, patchTextOf, someOf } from './patch-texts'
import { reaches } from './patches'
import { linkToPlace, placeKinds } from './place-link'
import { RiskMark, RiskPlate } from './risk'
import { riskDays } from './risk-days'
import { lookOfRisk } from './risk-look'
import { SecurityPage } from './security'
import type { SecurityFilter } from './security-filter'
import { CveLink, PlaceLink } from './security-links'
import { SeverityBar } from './severity'
import { totalOf } from './severity-names'
import { useServices } from './use-node'
import { useHardening } from './vulnerabilities'

export function SecurityOverviewPage() {
  return (
    <SecurityPage tab="Overview" textOf={({ scanTime, targets }) => `Scanned ${scanTime && when(scanTime)}: the node and ${count(targets.length - 1, 'image')}.`}>
      {(data) => (
        <>
          <Plate data={data} />
          <Places data={data} />
          <OtherProtection data={data} />
          <OverTime data={data} />
        </>
      )}
    </SecurityPage>
  )
}

/** What the address of this page says. */
interface Shown {
  /** Shows the places as a map. */
  map: true
  /** Shows also those that have nothing. */
  clean: true
  /** How many days the risk is shown for. Without it, a month. */
  days: 90 | 365
}

function Plate({ data }: { data: ListVulnerabilitiesResponse }) {
  const { risk = 0, patchedRisk = 0, vulnerabilities = 0, fixable = 0 } = data.totals ?? {}
  const [worst] = data.vulnerabilities
  const place = data.targets.find((target) => target.id === worst?.target)
  const attacked = new Set(data.vulnerabilities.filter((item) => item.exploited).map(({ id }) => id)).size
  const waiting = vulnerabilities - fixable
  return (
    <RiskPlate
      of={data}
      risk={risk}
      patched={patchedRisk}
      facts={
        vulnerabilities === 0
          ? ['No vulnerability is known.']
          : [
              <Fact filter={{}} number={vulnerabilities}>{`${vulnerabilities === 1 ? 'CVE' : 'CVEs'} in ${count(data.targets.filter((target) => totalOf(target) > 0).length, 'place')}`}</Fact>,
              <Fact filter={{ only: 'patch' }} number={fixable}>{`${fixable === 1 ? 'has' : 'have'} a patch`}</Fact>,
              waiting > 0 && <Fact filter={{ only: 'no-patch' }} number={waiting}>{`${waiting === 1 ? 'has' : 'have'} none yet`}</Fact>,
              attacked > 0 && (
                <Fact filter={{ only: 'attacked' }} number={attacked} bad>
                  {`${attacked === 1 ? 'is' : 'are'} attacked already`}
                </Fact>
              ),
            ]
      }
      note={
        worst &&
        place && (
          <span className="line-clamp-2">
            <CveLink id={worst.id} /> in <PlaceLink target={place} />: {worst.title.replace(/\.$/, '')}. {reaches[place.reach].text.replace(/^./, (first) => first.toUpperCase())}.
          </span>
        )
      }
    />
  )
}

/** A number of CVEs that leads to them. */
function Fact({ number, filter, bad, children }: { number: number; filter: SecurityFilter; bad?: boolean; children: string }) {
  return (
    <Link to="/security/cves" search={filter} className="hover:text-bone-1 decoration-bone-3 underline-offset-3 hover:underline">
      <strong className={`font-semibold ${bad ? 'text-red' : 'text-bone-1'}`}>{number}</strong> {children}
    </Link>
  )
}

function Places({ data }: { data: ListVulnerabilitiesResponse }) {
  const { map, clean: showsClean } = useSearch({ from: '/security' })
  const show = useShow<Shown>()
  const { targets, patches, vulnerabilities } = data
  const patchesOf = ({ id }: ScanTarget) => patches.filter((patch) => patch.target === id)
  const found = targets.filter((target) => target.scanTime && totalOf(target) > 0).sort((a, b) => b.risk - a.risk || totalOf(b) - totalOf(a))
  // Nobody knows what these have.
  const unknown = targets.filter((target) => !target.scanTime)
  const clean = targets.filter((target) => target.scanTime && totalOf(target) === 0)
  const attacked = new Set(vulnerabilities.filter((item) => item.exploited).map(({ target }) => target))
  const packagesOf = ({ id }: ScanTarget) => new Set(vulnerabilities.filter((item) => item.target === id).map((item) => item.package)).size
  const listed = [...found, ...unknown, ...(showsClean ? clean : [])]
  return (
    <Section title="Where they are" actions={found.length > 0 && <Filters label="Show as" filters={[{ title: 'List' }, { title: 'Map' }]} chosen={map ? 1 : 0} onChoose={(index) => show({ map: index === 1 || undefined, clean: undefined })} />}>
      {map && found.length > 0 ? (
        <TreeMap
          label="Where they are"
          fields={found.map((target) => {
            const { text } = patchTextOf(target, patchesOf(target))
            return { id: target.id, link: linkToPlace(target.id), size: target.risk, title: target.title, text: placeKinds[target.kind].title, note: attacked.has(target.id) ? `${text}. Attacks are known.` : text, value: <RiskMark large risk={target.risk} /> }
          })}
          rest={
            clean.length + unknown.length > 0 && (
              <>
                <span>
                  <span className="type-name text-bone-3 block">{clean.length > 0 ? `${clean.length} clean` : `${unknown.length} not scanned`}</span>
                  {clean.length > 0 && <span className="type-small text-bone-3">{unknown.length > 0 ? `${unknown.length} not scanned` : 'No CVE'}</span>}
                </span>
                <Button word="Show" label={clean.length > 0 ? 'Show the clean ones' : 'Show what is not scanned'} onClick={() => show({ map: undefined, clean: clean.length > 0 || undefined })} />
              </>
            )
          }
        />
      ) : (
        <>
          {listed.length > 0 && (
            <Table
              label="Where they are"
              rows={listed}
              rowKey={({ id }) => id}
              empty=""
              columns={[
                {
                  title: 'Place',
                  width: 336,
                  cell: (target) => (
                    <span className="flex gap-2">
                      <Icon name={placeKinds[target.kind].icon} className="text-bone-3 mt-0.5" />
                      <span className="min-w-0">
                        <NameLink {...linkToPlace(target.id)}>{target.title}</NameLink>
                        <span className="second-line">
                          {placeKinds[target.kind].title}
                          {target.image ? <LongName className="ml-1.5">{target.image}</LongName> : ` with ${count(target.packages, 'package')}`}
                        </span>
                      </span>
                    </span>
                  ),
                },
                { title: 'Risk', stack: 'side', width: 134, cell: ({ scanTime, risk }) => (scanTime ? <RiskMark risk={risk} /> : <span className="text-bone-3">Unknown</span>) },
                {
                  title: 'CVEs',
                  width: 157,
                  cell: (target) =>
                    totalOf(target) > 0 && (
                      <>
                        <SeverityBar numbers={target} />
                        {attacked.has(target.id) ? <span className="second-line">Attacks are known</span> : packagesOf(target) > 1 && <span className="second-line">In {packagesOf(target)} packages</span>}
                      </>
                    ),
                },
                { title: 'Reachable from', rank: 3, width: 134, cell: ({ reach }) => <span className="text-bone-2">{reaches[reach].title}</span> },
                {
                  title: 'Patch',
                  rank: 2,
                  width: 219,
                  cell: (target) => {
                    const { text, note, isThere } = patchTextOf(target, patchesOf(target))
                    return (
                      <>
                        <span className={isThere ? '' : 'text-bone-2'}>{text}</span>
                        {note && <span className="second-line">{note}</span>}
                      </>
                    )
                  },
                },
                {
                  title: '',
                  width: 140,
                  cell: (target) => (
                    <Actions>
                      <PlaceAction target={target} patches={patchesOf(target)} />
                    </Actions>
                  ),
                },
              ]}
            />
          )}
          {clean.length > 0 && (
            <FoldLine mark="good" first={listed.length === 0} action={<Button word={showsClean ? 'Hide' : 'Show'} label={showsClean ? 'Hide the clean ones' : 'Show the clean ones'} kind="link" onClick={() => show({ clean: showsClean ? undefined : true })} />}>
              {clean.length === targets.length ? 'All' : clean.length} {clean.length < targets.length && listed.length > 0 && !showsClean && 'more '}
              {clean.length === 1 ? 'is' : 'are'} clean{showsClean ? '.' : `: ${namesOf(clean)}.`}
            </FoldLine>
          )}
        </>
      )}
    </Section>
  )
}

/** How many names a sentence can have. */
const mostNames = 12

const namesOf = (targets: ScanTarget[]) => {
  const titles = targets.map(({ title }) => title)
  return titles.length > mostNames ? someOf(titles, mostNames) : listOf(titles)
}

/** What else protects the node. Each line is a fact of another page. */
function OtherProtection({ data }: { data: ListVulnerabilitiesResponse }) {
  const hardening = useHardening().data
  const services = useServices().data?.services
  const lines: (LedgerLine | false | undefined)[] = [hardening && hardeningLine(hardening.checkTime ? hardening.rules : undefined), services && servicesLine(services), isolationLine(data.targets, hardening?.rules), signatureLine(data.targets), acceptedLine(data)]
  return (
    <Section title="Other protection">
      <Ledger label="Other protection" lines={lines.filter((line) => line !== undefined && line !== false)} />
    </Section>
  )
}

type Rules = NonNullable<ReturnType<typeof useHardening>['data']>['rules']
type Services = NonNullable<ReturnType<typeof useServices>['data']>['services']

const strong = (value: number | string) => <strong className="text-bone-1 font-semibold">{value}</strong>

function hardeningLine(rules?: Rules): LedgerLine {
  const line = { title: 'Hardening', link: { to: '/security/hardening' } } as const
  if (!rules) return { ...line, mark: 'better', text: 'Nobody has compared the node with the rules yet.', action: <ChangeButton word="Check" subject="the hardening" change={{ case: 'checkHardening', value: {} }} /> }
  const { hold, of } = holding(rules)
  const open = rules.filter(isOpen).length
  const fixable = rules.filter(canFix).length
  if (open === 0) return { ...line, mark: 'good', text: hold === of ? `All ${of} rules hold.` : `${hold} of ${of} rules hold, and none is open.` }
  return {
    ...line,
    mark: 'better',
    text: (
      <>
        {hold} of {of} rules hold. {strong(open)} {open === 1 ? 'is' : 'are'} open{fixable > 0 && `, and Nodekeep can fix ${open === 1 ? 'it' : `${fixable === open ? 'all' : fixable} of them`}`}.
      </>
    ),
    action: <ButtonLink word="Show" label="Show the open rules" to="/security/hardening" />,
  }
}

function servicesLine(services: Services): LedgerLine {
  const line = { title: 'Services', link: { to: '/nodes/services' } } as const
  const names = services.filter(({ state, verdict }) => state === ServiceState.RUNNING && verdict === ServiceVerdict.NOT_NEEDED).map(({ name }) => `\`${name}\``)
  if (names.length === 0) return { ...line, mark: 'good', text: 'No service runs that nobody needs.' }
  return {
    ...line,
    mark: 'better',
    text: <Literals>{`${names.length > 4 ? someOf(names) : listOf(names)} ${names.length === 1 ? 'runs, and nothing here needs it' : 'run, and nothing here needs them'}.`}</Literals>,
    action: <ButtonLink word="Show" label="Show the services" to="/nodes/services" />,
  }
}

/** The rule of the hardening about containers says whether one of them can harm the node. */
function isolationLine(targets: ScanTarget[], rules: Rules = []): LedgerLine | undefined {
  const rule = rules.find(({ id }) => id === containerRule)
  if (!rule) return
  const line = { title: 'Isolation', link: { to: '/apps' } } as const
  const containers = new Set(targets.flatMap((target) => target.containers)).size
  if (rule.state === HardeningState.FULFILLED) return { ...line, mark: 'good', text: containers === 1 ? 'The only container is shut off from the node.' : `All ${containers} containers are shut off from the node.` }
  const names = [...new Set(rule.problems.map((problem) => problem.split(': ')[0] ?? ''))]
  return {
    ...line,
    mark: isOpen(rule) ? 'better' : 'off',
    text: `${names.length > 0 ? listOf(names) : 'Some containers'} ${names.length === 1 ? 'has' : 'have'} more rights on the node than an app needs.`,
    action: <ButtonLink word="Show" label="Show the rule for containers" to="/security/hardening" search={{ state: isOpen(rule) ? undefined : 'all', open: rule.id }} />,
  }
}

function signatureLine(targets: ScanTarget[]): LedgerLine | undefined {
  const images = targets.filter(({ kind }) => kind !== TargetKind.NODE)
  const unsigned = images.filter(({ signers }) => signers.length === 0)
  if (images.length === 0) return
  const line = { title: 'Signatures', link: { to: '/storage/images' } } as const
  if (unsigned.length === 0) return { ...line, mark: 'good', text: images.length === 1 ? 'The only image is signed by its maker.' : `All ${images.length} images are signed by their makers.` }
  return { ...line, mark: 'none', text: `${images.length - unsigned.length} of ${images.length} images are signed by their makers. For the others, nobody can check who has made them.` }
}

function acceptedLine({ accepted }: ListVulnerabilitiesResponse): LedgerLine {
  const line = { title: 'Accepted', link: { to: '/security/cves', search: { only: 'accepted' } } } as const
  if (accepted.length === 0) return { ...line, mark: 'none', text: 'No CVE is accepted.' }
  const { count: number, text } = acceptedText(accepted)
  return { ...line, mark: 'off', text: `${count(number, 'CVE')} ${text}`, action: <ButtonLink word="Show" label="Show the accepted CVEs" to="/security/cves" search={{ only: 'accepted' }} /> }
}

const spans = [
  { title: '30 days', days: undefined },
  { title: '90 days', days: 90 },
  { title: '1 year', days: 365 },
] as const

function OverTime({ data }: { data: ListVulnerabilitiesResponse }) {
  const { days = 30 } = useSearch({ from: '/security' })
  const show = useShow<Shown>()
  const { from, to, steps } = riskDays(data.days, days, data.scanTime)
  const last = steps.at(-1)
  const look = lookOfRisk(last?.value ?? 0)
  return (
    <Section title="Over time" note="The risk at the end of each day" actions={<Filters label="Time" filters={spans} chosen={spans.findIndex((span) => (span.days ?? 30) === days)} onChoose={(index) => show({ days: spans[index]?.days })} />}>
      {steps.length < 2 ? (
        <Empty>Nodekeep has just begun to measure.</Empty>
      ) : (
        <StepChart
          label={`The risk was ${steps[0]?.value} at the beginning, and is ${last?.value} now. ${steps.flatMap(({ day, value, event }) => (event ? [`${day}: ${event.code ?? ''}${event.text}, risk ${value}.`] : [])).join(' ')}`}
          steps={steps}
          from={from}
          to={to}
          top={100}
          lines={[0, 25, 50, 75, 100]}
          last={look}
        />
      )}
    </Section>
  )
}
