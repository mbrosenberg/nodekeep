import { useInfiniteQuery } from '@tanstack/react-query'
import { api, Topic } from '../api'
import { SubjectKind } from '../gen/nodekeep/v1/change_pb'
import type { App, AppVersion } from '../gen/nodekeep/v1/app_pb'
import { Actions, ChangeButton } from '../ui/action'
import { count, nameOf, when } from '../ui/format'
import { Difference, Load, LongName, Section, Status } from '../ui/parts'
import { Table } from '../ui/table'
import { AppPage } from './app-page'
import { HistoryTable } from './history-table'
import { useAppVersions } from './use-app-versions'

/** What has happened to an app, and how to take it back. */
export function AppHistoryPage() {
  return (
    <AppPage tab="History">
      {({ app }) => (
        <>
          <Versions app={app} />
          <Runs app={app} />
        </>
      )}
    </AppPage>
  )
}

function Versions({ app: { name, title, version: current } }: { app: App }) {
  return (
    <Section title="Versions" note="Each change of its compose.yaml or its source makes one">
      <Load from={useAppVersions(name)}>
        {({ versions }) => (
          <Table<AppVersion>
            label="Versions"
            rows={versions}
            rowKey={({ version }) => `version ${version}`}
            empty="There are no versions."
            compact
            detail={{
              can: ({ changes }) => changes.length > 0,
              label: ({ version }) => `What version ${version} changed`,
              of: ({ changes }) => <Difference lines={changes} />,
            }}
            columns={[
              {
                title: 'Version',
                width: 130,
                cell: ({ version }) => (
                  <span className="flex items-center gap-3 whitespace-nowrap">
                    {version}
                    {version === current && <Status mark="good">Runs</Status>}
                  </span>
                ),
              },
              { title: 'Images', stack: 'line', width: 420, cell: ({ images }) => images.map((image) => <LongName key={image} className="block">{image}</LongName>) },
              { title: 'What changed', stack: 'fact', width: 130, cell: ({ changes }) => (changes.length === 0 ? <span className="text-bone-3">Added</span> : count(changes.length, 'line')) },
              { title: 'When', stack: 'fact', width: 170, cell: ({ createTime }) => createTime && <span className="type-mono text-bone-3 whitespace-nowrap">{when(createTime)}</span> },
              { title: 'Who', rank: 3, width: 160, cell: ({ actor }) => <span className="text-bone-2">{nameOf(actor)}</span> },
              {
                title: '',
                width: 110,
                cell: ({ version }) => version !== current && <Actions><ChangeButton word="Restore" subject={`version ${version} of ${title}`} change={{ case: 'restoreAppVersion', value: { name, version } }} /></Actions>,
              },
            ]}
          />
        )}
      </Load>
    </Section>
  )
}

function Runs({ app: { name, title } }: { app: App }) {
  const history = useInfiniteQuery({
    queryKey: ['history', 'of app', name],
    queryFn: ({ signal, pageParam }) => api.listHistory({ subject: { kind: SubjectKind.WORKLOAD, name }, pageToken: pageParam, pageSize: 50 }, { signal }),
    initialPageParam: '',
    getNextPageParam: (page) => page.nextPageToken || undefined,
    meta: { topics: [Topic.RUNS] },
  })
  return (
    <Section title="Runs" note={`What has changed ${title}, and who did it`}>
      <Load from={history} waiting={<HistoryTable dated label="Runs" rows={undefined} empty="" />}>
        {({ pages }) => <HistoryTable dated label="Runs" rows={pages.flatMap(({ entries }) => entries)} empty={`Nothing has changed ${title} yet.`} more={history.hasNextPage ? () => void history.fetchNextPage() : undefined} />}
      </Load>
    </Section>
  )
}
