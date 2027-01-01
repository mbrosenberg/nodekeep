import { SubjectKind } from '../gen/nodekeep/v1/change_pb'
import type { Volume } from '../gen/nodekeep/v1/docker_pb'
import { Actions, ButtonLink, ChangeButton } from '../ui/action'
import { count, exactBytes, listOf } from '../ui/format'
import { EntryPage, Load, LongName } from '../ui/parts'
import { Table } from '../ui/table'
import { shortName } from './docker-names'
import { useVolumes } from './use-docker'
import { useVolumeSizes } from './use-volume-sizes'

const unused = ({ containers }: Volume) => containers.length === 0

export function VolumesPage() {
  const { data: { sizes = {} } = {} } = useVolumeSizes()
  const volumes = useVolumes()
  const all = volumes.data?.volumes ?? []
  const free = all.filter(unused).length
  return (
    <EntryPage entry="storage" tab="Volumes" text={`Where apps keep their data.${all.length > 0 ? ` ${count(all.length, 'volume')}, ${free === 0 ? 'all in use' : `${free} of them not in use`}.` : ''}`}>
      <Load from={volumes}>
        {({ volumes }) => (
          <Table
            label="Volumes"
            rows={volumes}
            rowKey={({ name }) => name}
            empty="There is no volume on this node."
            compact
            columns={[
              { title: 'Volume', width: 360, cell: ({ name }) => <LongName>{shortName(name)}</LongName> },
              { title: 'App', width: 180, order: (a, b) => a.app.localeCompare(b.app), cell: ({ app }) => app },
              { title: 'Used by', width: 260, rank: 3, stack: 'fact', cell: (volume) => <span className="text-bone-3">{unused(volume) ? 'Not in use' : listOf(volume.containers)}</span> },
              {
                title: 'Size',
                width: 120,
                align: 'right',
                order: (a, b) => Number((sizes[a.name] ?? 0n) - (sizes[b.name] ?? 0n)),
                cell: ({ name }) => sizes[name] !== undefined && <span className="whitespace-nowrap">{exactBytes(sizes[name], 2)}</span>,
              },
              {
                title: '',
                width: 190,
                keep: true,
                cell: (volume) => {
                  const name = shortName(volume.name)
                  return (
                    <Actions about={{ kind: SubjectKind.VOLUME, name: volume.name }}>
                      {volume.hasFiles && (
                        <span className="mr-2 last:mr-0">
                          <ButtonLink word="Show files" kind="link" label={`Show files of ${name}`} to="/storage/files" search={{ volume: volume.name }} />
                        </span>
                      )}
                      {unused(volume) && <ChangeButton word="Remove" subject={name} change={{ case: 'removeVolume', value: { name: volume.name } }} />}
                    </Actions>
                  )
                },
              },
            ]}
          />
        )}
      </Load>
    </EntryPage>
  )
}
