import { Link } from '@tanstack/react-router'
import type { ScanTarget } from '../gen/nodekeep/v1/security_pb'
import type { Container } from '../gen/nodekeep/v1/workload_pb'
import { ButtonLink } from '../ui/action'
import { count, when } from '../ui/format'
import { Line, Load, LongName, Rows, Section } from '../ui/parts'
import { RowContext } from '../ui/row-context'
import { type Column, Table } from '../ui/table'
import { AppPage } from './app-page'
import { mainFirst } from './app-row'
import { reaches } from './patches'
import { Place } from './security-place'
import { useContainer } from './use-container'
import { useSecurity } from './vulnerabilities'

const columns: Column<ScanTarget>[] = [
  {
    title: 'Image',
    width: 420,
    cell: ({ containers, image }) => (
      <>
        <span className="type-name flex flex-wrap gap-x-3">
          {containers.map((name) => (
            <Link key={name} to="/containers/$name" params={{ name }} className="target hover:underline">
              {name}
            </Link>
          ))}
        </span>
        <LongName className="text-bone-3 mt-px block">{image}</LongName>
      </>
    ),
  },
  { title: 'Signed by', stack: 'line', width: 300, cell: ({ signers }) => (signers.length > 0 ? signers.map((signer) => <LongName key={signer} className="block">{signer}</LongName>) : <span className="text-bone-3">Nobody has signed it</span>) },
  { title: 'Reachable from', stack: 'fact', width: 160, cell: ({ reach }) => reaches[reach].title },
  { title: 'Scanned', stack: 'fact', width: 180, cell: ({ scanTime, packages }) => (scanTime ? <>{when(scanTime)}<span className="second-line">{count(packages, 'package')}</span></> : <span className="text-bone-3">Not yet</span>) },
]

/** What protects an app, and what does not: its risk, its packages, who made its images, and what its containers may do. */
export function AppSecurityPage() {
  const security = useSecurity()
  return (
    <AppPage tab="Security">
      {({ app, workload, targets }) => (
        <>
          {/* The button at the top is the one that the page is for. */}
          <RowContext value>
            <Load from={security}>
              {(data) => (
                <Place
                  data={data}
                  targets={targets}
                  more={
                    <Section title="Images" note="Where they come from">
                      <Table label="Images" columns={columns} rows={targets} rowKey={({ id }) => id} empty="It has no containers now." />
                    </Section>
                  }
                />
              )}
            </Load>
          </RowContext>
          {workload && workload.containers.length > 0 && (
            <Section title="Isolation" note="What keeps a break-in inside of a container" actions={<ButtonLink word="Change" label={`Change the compose.yaml of ${app.title}`} to="/apps/$name/compose" params={{ name: app.name }} />}>
              <Rows label="Isolation">
                {mainFirst(workload.containers, workload, ({ name }) => name).map((container) => (
                  <Isolation key={container.name} container={container} />
                ))}
              </Rows>
            </Section>
          )}
        </>
      )}
    </AppPage>
  )
}

function Isolation({ container: { name } }: { container: Container }) {
  const checks = useContainer(name, { usage: false }).data?.isolation
  const open = checks?.filter(({ passed }) => !passed) ?? []
  return (
    <li className="grid gap-x-5 gap-y-1 py-3 md:grid-cols-[minmax(0,1fr)_minmax(0,2fr)]">
      <span>
        <span className="type-name">{name}</span>
        <span className="second-line">{checks && `${checks.length - open.length} of ${count(checks.length, 'check')} pass`}</span>
      </span>
      <span className="flex flex-col gap-1">
        {checks && open.length === 0 && <Line mark="good">Nothing is open</Line>}
        {open.map(({ title }) => (
          <Line key={title} mark="better">
            {title}
          </Line>
        ))}
      </span>
    </li>
  )
}
