import { useParams, useSearch } from '@tanstack/react-router'
import { api, Topic, useCall } from '../api'
import type { GetContainerResponse } from '../gen/nodekeep/v1/container_pb'
import { type DatabaseCheck, DatabaseCheckState, DatabaseProblemPlace, type DatabaseTest, type DatabaseVersion, type GetDatabaseUpgradeResponse } from '../gen/nodekeep/v1/database_pb'
import { Button, ButtonLink, ChangeButton } from '../ui/action'
import { bytes, dayInText, duration, when } from '../ui/format'
import { Icon } from '../ui/icons'
import { Empty, Load, LongName, Note, Page, Section, Status } from '../ui/parts'
import { Table } from '../ui/table'
import { useForm } from '../ui/propose'
import { pathOf } from './container-path'
import { CheckVersions } from './update'
import { stepsOf } from './upgrade-steps'

/** Moves the data of a database to a newer version that cannot read its files. */
export function DatabasePage() {
  const { name: app } = useParams({ from: '/apps/$name/database' })
  const { container } = useSearch({ from: '/apps/$name/database' })
  const details = useCall(['container', container], (signal) => api.getContainer({ name: container }, { signal }), { topics: [Topic.WORKLOADS] })
  return <Load from={details}>{(details) => <Found app={app} details={details} container={container} />}</Load>
}

function Found({ app, details, container }: { app: string; details: GetContainerResponse; container: string }) {
  const { service } = details
  const upgrade = useCall(['database', app, service], (signal) => api.getDatabaseUpgrade({ app, service }, { signal }), { topics: [Topic.WORKLOADS, Topic.BACKUPS, Topic.DOCKER, Topic.SECURITY] })
  const size = upgrade.data?.sizeBytes
  return (
    <Page title={`Update the database of ${details.workloadTitle}`} path={pathOf(details)} text={size ? `${container}, ${bytes(size)}` : container}>
      <Load from={upgrade}>{(upgrade) => <Upgrade app={app} upgrade={upgrade} container={container} />}</Load>
    </Page>
  )
}

function Upgrade({ app, upgrade, container }: { app: string; upgrade: GetDatabaseUpgradeResponse; container: string }) {
  const { appTitle, database, now, newer, problem, backup, test } = upgrade
  // It keeps nothing: the page has no fields.
  const { propose, cancel } = useForm({ to: '/apps/$name/data', params: { name: app } }, { savedBy: () => undefined })
  const change = { app, service: database?.service, image: newer?.image }
  const moves = 'Another major version cannot read its files, so Nodekeep moves the data.'
  if (!newer && !database?.looked) return <NotLooked container={container} />
  if (!newer) return <Empty>{database?.title || container} is the newest version that Nodekeep knows for {appTitle}.</Empty>
  return (
    <>
      {database?.lastFixTime ? (
        <Note mark="look" title={`${database.title} gets no more security fixes`}>
          Its last version came on {dayInText(database.lastFixTime)}. {moves}
        </Note>
      ) : (
        <p className="type-sentence text-bone-2">{moves}</p>
      )}
      <div className="grid items-center gap-x-5 gap-y-3 md:grid-cols-[1fr_auto_1fr]">
        <Version title="Now" version={now} />
        <Icon name="arrow" className="text-bone-3 mx-auto max-md:rotate-90" />
        <Version title="Then" version={newer} isNew />
      </div>
      {problem ? (
        <Note title="Nodekeep cannot move the data" action={<ProblemAction app={app} upgrade={upgrade} />}>
          {problem}
        </Note>
      ) : (
        <>
          <Section
            title={test ? 'Tried with a copy' : 'Not tried yet'}
            note={test?.createTime && `${when(test.createTime)}, ${appTitle} kept running`}
            actions={<ChangeButton word="Test" subject={`the update of ${container}`} change={{ case: 'testDatabaseUpgrade', value: change }} />}
          >
            {test ? <Tried test={test} newer={newer} /> : <Empty>A test moves a copy of the data. It shows whether all of it fits, and how long that takes. {appTitle} goes on meanwhile.</Empty>}
          </Section>
          {!backup && (
            <Note mark="look" title={`There is no backup of ${appTitle}`} action={<ButtonLink word="Add place" label="Add a place for backups" to="/backups/target" />}>
              The old data stays on this node, but Nodekeep has no place for a backup before the update.
            </Note>
          )}
          <WhatHappens upgrade={upgrade} />
        </>
      )}
      <div className="flex gap-2">
        {!problem && !test?.problem && <Button word="Update" label={`Update ${container} to ${newer.title}`} kind={test ? 'filled' : 'outlined'} busy={propose.isPending} onClick={() => propose.mutate({ case: 'upgradeDatabase', value: change })} />}
        <Button word="Cancel" onClick={cancel} />
      </div>
    </>
  )
}

function NotLooked({ container }: { container: string }) {
  return (
    <Note mark="none" title="Nodekeep has not looked for a newer version yet" action={<CheckVersions containers={[container]} />}>
      It does so every hour.
    </Note>
  )
}

/** Solves what keeps the data from moving, or leads to where somebody can do that. */
function ProblemAction({ app, upgrade: { appTitle, newer, problemPlace } }: { app: string; upgrade: GetDatabaseUpgradeResponse }) {
  switch (problemPlace) {
    case DatabaseProblemPlace.COMPOSE:
      return <ButtonLink word="Change" label={`Change the compose.yaml of ${appTitle}`} to="/apps/$name/compose" params={{ name: app }} />
    case DatabaseProblemPlace.VOLUME:
      return <ChangeButton word="Remove" subject={`the volume ${newer?.volume}`} change={{ case: 'removeVolume', value: { name: newer?.volume } }} />
    case DatabaseProblemPlace.STORAGE:
      return <ButtonLink word="Show" label="Show the storage of the node" to="/storage" />
    default:
      return <ButtonLink word="Show" label={`Show ${appTitle}`} to="/apps/$name" params={{ name: app }} />
  }
}

function Version({ title, version, isNew }: { title: string; version?: DatabaseVersion; isNew?: boolean }) {
  if (!version) return null
  return (
    <div className="min-w-0">
      <p className="type-small text-bone-3">{title}</p>
      <p className="type-figure-small my-1">{version.title}</p>
      <p className="type-sentence text-bone-2">
        <LongName>{version.image}</LongName>
        {version.volume && <>, {isNew ? 'new volume' : version.volume.startsWith('/') ? 'folder' : 'volume'} <LongName>{version.volume}</LongName></>}
      </p>
    </div>
  )
}

const numberOf = (title: string) => title.split(' ').at(-1) ?? ''

function StateOfCheck({ check }: { check: DatabaseCheck }) {
  if (check.state === DatabaseCheckState.DIFFERENT) return <Status mark="wrong">different</Status>
  if (check.state === DatabaseCheckState.WRITTEN) return <Status mark="good">changed meanwhile</Status>
  return <Status mark="good">{check.now === check.newer ? 'same' : 'good'}</Status>
}

function Tried({ test, newer }: { test: DatabaseTest; newer: DatabaseVersion }) {
  return (
    <>
      {test.problem && <Note title="The update would not work">{test.problem}</Note>}
      {test.checks.length > 0 && (
        <Table<DatabaseCheck>
          label="Tried with a copy"
          rows={test.checks}
          rowKey={(check) => check.title}
          empty=""
          columns={[
            {
              title: 'Check',
              cell: (check) => (
                <>
                  {check.title}
                  {/* The two columns with it need more space. */}
                  <span className="text-bone-3 block @min-[800px]:hidden">{check.now ? `Now ${check.now}, then ${check.newer}` : check.newer}</span>
                </>
              ),
            },
            { title: 'Now', rank: 3, cell: (check) => check.now },
            { title: `With ${numberOf(newer.title)}`, rank: 3, cell: (check) => check.newer },
            { title: 'Result', cell: (check) => <StateOfCheck check={check} /> },
          ]}
        />
      )}
    </>
  )
}

function WhatHappens({ upgrade }: { upgrade: GetDatabaseUpgradeResponse }) {
  const steps = stepsOf(upgrade).map((step, index) => ({ ...step, title: `${index + 1}. ${step.title}` }))
  const timed = steps.some(({ seconds }) => seconds !== undefined)
  return (
    <Section title="What happens">
      <Table
        label="What happens"
        rows={steps}
        rowKey={(step) => step.title}
        empty=""
        columns={[
          { title: 'Step', cell: (step) => step.title },
          ...(timed ? [{ title: 'Takes about', cell: ({ seconds }: (typeof steps)[number]) => seconds !== undefined && duration(seconds * 1000) }] : []),
          {
            title: upgrade.appTitle,
            cell: (step) => (
              <>
                {/* Without the heads of the columns, it says what it is about. */}
                <span className="@min-[640px]:hidden">{upgrade.appTitle} </span>
                {step.runs ? 'runs' : 'stands still'}
              </>
            ),
          },
        ]}
      />
    </Section>
  )
}
