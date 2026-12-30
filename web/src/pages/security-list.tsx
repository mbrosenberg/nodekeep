import { useNavigate } from '@tanstack/react-router'
import { type ReactNode, useDeferredValue, useMemo } from 'react'
import type { ScanTarget } from '../gen/nodekeep/v1/security_pb'
import { ButtonLink, Filters } from '../ui/action'
import { ChoiceField, SearchField } from '../ui/form'
import { type Facts, fitsIn, isIn, placesOf, type SecurityFilter, type Trait, traits } from './security-filter'
import { severities, severityNames } from './severity-names'
import { useSecurityFilter } from './use-security-filter'
import { useWorkloads } from './use-workloads'

const choices = [undefined, ...severities.map(([, severity]) => severity)]

interface FilteredProps<T> {
  items: T[]
  targets: ScanTarget[]
  factsOf: (item: T) => Facts
  /** What makes sense to look for among these items, and what the list says before. */
  only?: Partial<Record<Trait, (item: T) => boolean>>
  none?: string
  /** What the text can be, such as "CVE or app". */
  search: string
  /** Shows the items that fit, and gets the targets in the place if somebody has chosen one. */
  children: (items: T[], places: ScanTarget[]) => ReactNode
}

/** Lets somebody choose what a list about security shows. */
export function Filtered<T>({ items, targets, factsOf, only, none = '', search, children }: FilteredProps<T>) {
  const navigate = useNavigate()
  const filter = useSecurityFilter()
  const workloads = useWorkloads().data
  const wanted = useDeferredValue(filter)
  const facts = useMemo(() => items.map((item) => ({ item, facts: factsOf(item) })), [items, factsOf])
  const found = useMemo(() => {
    const fits = fitsIn(wanted)
    return facts.filter(({ item, facts }) => fits(facts) && (!wanted.only || only?.[wanted.only]?.(item)))
  }, [facts, wanted, only])
  const shown = useMemo(() => {
    const rows = found.filter(({ facts }) => !wanted.severity || facts.severities.includes(wanted.severity))
    return children(rows.map(({ item }) => item), wanted.where ? targets.filter((target) => isIn(wanted.where, target)) : [])
  }, [found, wanted, targets, children])

  const change = (changed: SecurityFilter) => void navigate({ to: '.', search: { ...filter, ...changed }, replace: true })
  const counts = choices.map((severity) => (severity ? found.filter(({ facts }) => facts.severities.includes(severity)).length : found.length))
  return (
    <>
      <div role="search" aria-label="Filter" className="flex flex-wrap items-center gap-2">
        <div className="w-56 max-md:w-full">
          <ChoiceField title="Where" none="Everywhere" value={filter.where} onChange={(where) => change({ where })} groups={placesOf(targets[0]?.title ?? 'The node', workloads, filter.where)} />
        </div>
        {only && (
          <div className="w-56 max-md:w-full">
            <ChoiceField title="Only" none={none} value={filter.only} onChange={(only) => change({ only: only as Trait | undefined })} groups={[['', (Object.keys(only) as Trait[]).map((trait) => [trait, traits[trait]])]]} />
          </div>
        )}
        <div className="min-w-56 flex-1 max-md:w-full max-md:flex-none">
          <SearchField title={search} value={filter.text ?? ''} onChange={(text) => change({ text: text || undefined })} />
        </div>
      </div>
      <div className="flex flex-wrap items-center gap-2">
        <Filters filters={choices.map((severity, index) => `${severity ? severityNames[severity] : 'All'} ${counts[index]}`)} chosen={choices.findIndex((severity) => severity === filter.severity)} onChoose={(index) => change({ severity: choices[index] })} />
        {Object.values(filter).some(Boolean) && (
          <span className="ml-auto">
            <ButtonLink word="Show all" to="." search={{}} replace />
          </span>
        )}
      </div>
      {shown}
    </>
  )
}
