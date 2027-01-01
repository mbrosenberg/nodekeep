import { type ReactNode, useDeferredValue, useMemo, useState } from 'react'
import type { ScanTarget } from '../gen/nodekeep/v1/security_pb'
import { ButtonLink, Filters } from '../ui/action'
import { ChoiceField, SearchField } from '../ui/form'
import { FilterRow } from '../ui/table-parts'
import { useShow } from '../ui/way-back'
import { type Facts, fitsIn, placesOf, type SecurityFilter, type Trait, traits } from './security-filter'
import { severities, severityNames } from './severity-names'
import { useSecurityFilter } from './use-security-filter'
import { useWorkloads } from './use-workloads'

const choices = [undefined, ...severities.map(([, severity]) => severity)]

/** What a table needs to let somebody choose its rows. */
export interface Chosen {
  chosen: string[]
  onChoose: (keys: string[]) => void
}

interface FilteredProps<T, Row> {
  items: T[]
  targets: ScanTarget[]
  factsOf: (item: T) => Facts
  /** What makes sense to look for among these items, and what the list says before. */
  only?: Partial<Record<Trait, (item: T) => boolean>>
  /** What somebody can choose there, if that is more than only tests. */
  offers?: Trait[]
  none: string
  /** What the text can be, such as "CVE or app". */
  search: string
  /** Makes the rows of the list, where one can stand for several items. */
  rowsOf: (items: T[]) => Row[]
  rowKey: (row: Row) => string
  /** The buttons for the rows that somebody has chosen. */
  actionsFor?: (rows: Row[]) => ReactNode
  /** Shows the rows that fit. */
  children: (rows: Row[], choice: Chosen) => ReactNode
}

/** Lets somebody choose what a list about security shows, and some of its rows. */
export function Filtered<T, Row>({ items, targets, factsOf, only, offers = Object.keys(only ?? {}) as Trait[], none, search, rowsOf, rowKey, actionsFor, children }: FilteredProps<T, Row>) {
  const filter = useSecurityFilter()
  const workloads = useWorkloads().data
  const wanted = useDeferredValue(filter)
  const [keys, setKeys] = useState<string[]>([])
  const facts = useMemo(() => items.map((item) => ({ item, facts: factsOf(item) })), [items, factsOf])
  const found = useMemo(() => {
    const fits = fitsIn(wanted)
    return facts.filter(({ item, facts }) => fits(facts) && ((wanted.only && only?.[wanted.only])?.(item) ?? true))
  }, [facts, wanted, only])
  // The rows for each severity that somebody can choose.
  const lists = useMemo(
    () => choices.map((severity) => ({ severity, rows: rowsOf(found.filter(({ facts }) => !severity || facts.severities.includes(severity)).map(({ item }) => item)) })),
    [found, rowsOf],
  )
  const rows = useMemo(() => lists.find(({ severity }) => severity === wanted.severity)?.rows ?? [], [lists, wanted])
  const shown = useMemo(() => children(rows, { chosen: keys, onChoose: setKeys }), [rows, keys, children])
  // A scan can take one away while it is chosen.
  const selected = rows.filter((row) => keys.includes(rowKey(row)))

  const change = useShow<SecurityFilter>()
  return (
    <>
      <FilterRow chosen={actionsFor && { count: selected.length, onClear: () => setKeys([]), actions: actionsFor(selected) }}>
        {selected.length === 0 && (
          <>
            <SearchField title={search} value={filter.text ?? ''} onChange={(text) => change({ text: text || undefined })} />
            <ChoiceField title="Where" none="Everywhere" value={filter.where} onChange={(where) => change({ where })} groups={placesOf(targets[0]?.title ?? 'The node', workloads, filter.where)} />
            <ChoiceField title="Only" none={none} value={filter.only} onChange={(only) => change({ only: only as Trait | undefined })} groups={[['', offers.map((trait) => [trait, traits[trait]])]]} />
            {Object.values(filter).some(Boolean) && <ButtonLink word="Show all" to="." search={{}} replace />}
            <span className="sm:ml-auto">
              <Filters label="Severity" filters={lists.map(({ severity, rows }) => ({ title: severity ? severityNames[severity] : 'All', count: rows.length }))} chosen={choices.findIndex((severity) => severity === filter.severity)} onChoose={(index) => change({ severity: choices[index] })} />
            </span>
          </>
        )}
      </FilterRow>
      {shown}
    </>
  )
}
