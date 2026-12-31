import { useSearch } from '@tanstack/react-router'
import { DiskHealth, type GetMoveOptionsResponse, type MovableApp, type MoveTarget } from '../gen/nodekeep/v1/node_pb'
import { ButtonLink, ChangeButton } from '../ui/action'
import { useDraft } from '../ui/draft'
import { Choice, SaveOrCancel, Toggle } from '../ui/form'
import { bytes, listOf, part } from '../ui/format'
import { Icon } from '../ui/icons'
import { Empty, Lines, Load, Meter, Note, Page, Section, Table } from '../ui/parts'
import { useForm } from '../ui/propose'
import { about, contentOf, moving, sizeOf, type Sizes, timesOf } from './move'
import { useBackups } from './use-backups'
import { useMoveOptions, useMoveSizes } from './use-move-options'
import { useNode } from './use-node'

export function MoveDataPage() {
  const { data: node } = useNode()
  const { disk = '' } = useSearch({ from: '/nodes/storage/move' })
  return (
    <Page
      title="Move data"
      text="Apps keep their addresses, settings and versions."
      path={[
        { title: node?.hostName ?? 'Node', link: { to: '/nodes' } },
        { title: 'Storage', link: { to: '/nodes/storage' } },
      ]}
    >
      <Load from={useMoveOptions()}>{(options) => <MoveForm key={disk} from={disk} options={options} />}</Load>
    </Page>
  )
}

const healths: Record<DiskHealth, string> = {
  [DiskHealth.UNSPECIFIED]: '',
  [DiskHealth.GOOD]: ', health is good',
  [DiskHealth.WEAK]: ', health is weak',
  [DiskHealth.FAILING]: ', about to fail',
}

/** from is the name of the disk whose data moves. It is empty for that with the system. */
function MoveForm({ from, options: { apps, targets, backups } }: { from: string; options: GetMoveOptionsResponse }) {
  const here = apps.filter((app) => app.parts.some(({ disk }) => disk === from))
  const fixed = from ? apps.filter((app) => !here.includes(app) && app.stays.some(({ disk }) => disk === from)) : []
  const others = targets.filter(({ name }) => name !== from)
  const usable = others.filter(({ blocked }) => !blocked)
  const source = targets.find(({ name }) => name === from)
  const leaves = source?.health === DiskHealth.WEAK || source?.health === DiskHealth.FAILING
  const { draft, change, savedBy } = useDraft<{ apps?: string[]; disk?: string }>(`move ${from}`, { apps: undefined, disk: undefined })
  const { propose, cancel } = useForm({ to: '/nodes/storage' }, savedBy)
  // Until somebody chooses, this follows what the node says.
  const names = draft.apps ?? (leaves || here.length === 1 ? here.map(({ name }) => name) : [])
  const chosen = here.filter(({ name }) => names.includes(name))
  const target = usable.length === 1 ? usable[0] : usable.find(({ name }) => name === draft.disk)
  const measured = useMoveSizes(apps.flatMap(({ parts }) => parts.map(({ path }) => path)))
  const sizes = measured.data?.sizes
  const size = target && sizeOf(moving(chosen, sizes, target.name))
  const full = target && size !== undefined && size > Number(target.freeBytes)
  if (here.length + fixed.length === 0) return <Empty>No app has data on {source ? `the disk ${source.displayName}` : 'this disk'} that can move.</Empty>
  return (
    <form
      className="flex flex-col gap-6"
      onSubmit={(event) => {
        event.preventDefault()
        if (target) propose.mutate({ case: 'moveData', value: { apps: chosen.map(({ name }) => name), disk: target.name } })
      }}
    >
      <div className="grid items-start gap-6 md:grid-cols-2">
        <Section title="What">
          <Lines>
            {here.map((app) => (
              <Toggle
                key={app.name}
                title={app.title}
                text={
                  <>
                    {contentOf(moving([app], sizes, target?.name)) ?? (measured.isPending ? 'Nodekeep still measures it' : 'Nodekeep cannot measure it')}
                    <Stays app={app} />
                  </>
                }
                checked={chosen.includes(app)}
                onChange={(on) => change({ apps: on ? [...names, app.name] : names.filter((name) => name !== app.name) })}
              />
            ))}
            {fixed.map((app) => (
              <div key={app.name} className="text-muted px-4 py-2.5">
                {app.title}
                <Stays app={app} />
              </div>
            ))}
          </Lines>
        </Section>
        <Section title="To which disk">
          {others.length > 0 ? (
            <Choice
              label="To which disk"
              value={target?.name}
              onChange={(disk) => change({ disk })}
              options={others.map(({ name, displayName, freeBytes, health, blocked }) => ({
                value: name,
                title: displayName,
                text: blocked || `${bytes(freeBytes)} free${healths[health]}`,
                disabled: blocked !== '',
              }))}
            />
          ) : (
            <Empty>There is no other disk in use.</Empty>
          )}
        </Section>
      </div>
      {target && chosen.length > 0 && <Plan apps={chosen} sizes={sizes} targets={targets} target={target} backups={backups} />}
      {full && (
        <Note tone="high" title={`There is not enough space on ${target.displayName}`}>
          It needs {bytes(size)}, and {bytes(target.freeBytes)} are free. Nodekeep leaves some space for everything else on the disk.
        </Note>
      )}
      <SaveOrCancel word="Move data" cancel={cancel} disabled={!target || chosen.length === 0 || full} pending={propose.isPending} />
    </form>
  )
}

/** What does not go with an app, each with the reason. */
const Stays = ({ app }: { app: MovableApp }) =>
  app.stays.map(({ text }) => (
    <span key={text} className="text-muted block font-sans break-words">
      {text}
    </span>
  ))

function Plan({ apps, sizes, targets, target, backups }: { apps: MovableApp[]; sizes: Sizes; targets: MoveTarget[]; target: MoveTarget; backups: boolean }) {
  const { data: known } = useBackups(backups)
  const saved = apps.filter(({ noBackup }) => backups && !noBackup)
  const parts = moving(apps, sizes, target.name)
  const sources = targets.filter(({ name }) => parts.some(({ disk }) => disk === name))
  const times = timesOf(
    apps,
    sizes,
    targets,
    target,
    saved.filter(({ name }) => !known?.items.some((item) => item.name === name && item.backups.length > 0)),
  )
  const titles = apps.map(({ title }) => title)
  const [one] = titles
  const all = allOf(titles)
  const silent = `${listOf(titles)} ${titles.length === 1 ? 'does' : 'do'} not answer`
  const steps = [
    { title: titles.length === 1 ? `Copy while ${one} runs` : 'Copy while the apps run', time: times?.copy },
    { title: `Stop ${all}, copy the rest`, time: times?.rest, meanwhile: silent },
    { title: `Compare every file, start ${all}`, time: times?.compare, meanwhile: silent },
    { title: 'Keep the old copy for 7 days', meanwhile: 'Until then, Undo brings everything back quickly' },
  ]
  if (saved.length > 0) steps.unshift({ title: `Back up ${saved.length === apps.length ? all : listOf(saved.map(({ title }) => title))}`, time: times?.backup })
  return (
    <>
      <div className="flex items-center gap-x-4 gap-y-2 max-md:flex-col max-md:items-stretch">
        <div className="flex min-w-0 flex-1 flex-col gap-3">
          {sources.map((source) => (
            <Room key={source.name} disk={source} change={-(sizeOf(parts.filter(({ disk }) => disk === source.name)) ?? NaN)} />
          ))}
        </div>
        <Icon name="right" size={20} className="text-primary flex-none self-center max-md:rotate-90" />
        <div className="min-w-0 flex-1">
          <Room disk={target} change={sizeOf(parts) ?? NaN} />
        </div>
      </div>
      <Section title="What happens">
        <Table
          label="What happens"
          rows={steps.map((step, index) => ({ ...step, number: index + 1 }))}
          rowKey={({ title }) => title}
          empty=""
          columns={[
            { title: 'Step', cell: ({ number, title }) => `${number}. ${title}` },
            { title: 'Takes about', cell: ({ time }) => time !== undefined && about(time) },
            { title: 'Meanwhile', below: true, cell: ({ meanwhile }) => meanwhile && <span className="text-muted">{meanwhile}</span> },
          ]}
        />
      </Section>
      {!backups && (
        <Note tone="high" title="There is no place for backups" action={<ButtonLink word="Add place" label="Add a place for backups" quiet to="/backups/target" />}>
          If a disk breaks while Nodekeep copies, nothing brings the data back.
        </Note>
      )}
      {backups &&
        apps
          .filter(({ noBackup }) => noBackup)
          .map(({ name, title, noBackup }) => (
            <Note key={name} tone="high" title={`There is no new backup of ${title} before`} action={<ChangeButton word="Back up" subject={title} quiet change={{ case: 'backUp', value: { items: [name] } }} />}>
              The last one has failed: {noBackup}
            </Note>
          ))}
    </>
  )
}

const allOf = ([one, ...others]: string[]) => (others.length === 0 ? one : others.length === 1 ? 'both' : 'all')

/** How full a disk is now, and once the data has come or gone. change is NaN while nobody knows how much that is. */
function Room({ disk: { displayName, title, usedBytes, totalBytes }, change }: { disk: MoveTarget; change: number }) {
  const after = Math.max(0, Number(usedBytes) + change)
  const total = Number(totalBytes)
  return (
    <section aria-label={`Space on ${displayName}`} className="card flex flex-col gap-1.5 px-4 py-3">
      <div className="flex flex-wrap items-center gap-x-2.5">
        <Icon name="disk" size={16} className="text-muted" />
        <h3 className="text-sm">{displayName}</h3>
        <span className="text-muted">
          {title}, {bytes(totalBytes)}
        </span>
      </div>
      {[
        { when: 'Now', used: Number(usedBytes) },
        { when: 'After', used: after },
      ].map(({ when, used }) => (
        <div key={when} className="grid grid-cols-[3rem_1fr_auto] items-center gap-3">
          <span className="text-muted">{when}</span>
          <Meter wide value={Number.isNaN(used) ? 0 : used / Math.max(total, 1)} label={`${when} used on ${displayName}`} />
          <span className="whitespace-nowrap">{Number.isNaN(used) ? 'Not known yet' : part(used, total)}</span>
        </div>
      ))}
    </section>
  )
}
