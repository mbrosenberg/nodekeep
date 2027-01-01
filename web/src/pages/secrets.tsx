import { type Timestamp, timestampMs } from '@bufbuild/protobuf/wkt'
import { Link, Outlet, useSearch } from '@tanstack/react-router'
import { type ReactNode, useEffect, useState } from 'react'
import { api, Topic, useCall } from '../api'
import type { GetSecretResponse, ListSecretsResponse, Secret, SecretOwner, SecretUse, SecretVersion } from '../gen/nodekeep/v1/secret_pb'
import { Actions, Button, ButtonLink, ChangeButton, Filters, Slot } from '../ui/action'
import { SearchField } from '../ui/form'
import { count, dayInText, lately, nameOf } from '../ui/format'
import { Facts, Line, Load, Note, Page, Status } from '../ui/parts'
import { RowContext } from '../ui/row-context'
import { type Column, type Rows, Table } from '../ui/table'
import { FilterRow } from '../ui/table-parts'
import { useShow } from '../ui/way-back'
import { finds, nothing, wordsOf } from './security-filter'
import { afterChange, appOf, isOfApp, keyOfSecret, lastRead, readersOf } from './secret-texts'
import { useSecretValue } from './use-secret-value'
import { useSecrets } from './use-secrets'

const subjectOf = ({ name, owner }: Secret) => `${name} of ${owner}`

/** Apps whose containers still run with an older value, each with what helps. */
export function Outdated({ secrets }: { secrets: Secret[] }) {
  const old = secrets.filter((secret) => secret.outdatedContainers.length > 0)
  const paths = [...new Set(old.map((secret) => secret.path))]
  return paths.map((path) => ({ path, secrets: old.filter((secret) => secret.path === path) })).map(({ path, secrets }) => (
    <Note
      key={path}
      mark="look"
      title={`${secrets[0]?.owner} still runs with an old ${secrets.map((secret) => secret.name).join(', ')}`}
      action={<ChangeButton word="Restart" subject={secrets[0]?.owner ?? ''} change={{ case: 'restart', value: { workload: appOf(path), container: '' } }} />}
    >
      It gets the new value when it starts again.
    </Note>
  ))
}

function UsedBy({ secret: { path, containers, outdatedContainers } }: { secret: Secret }) {
  if (containers.length === 0) return isOfApp({ path }) ? <span className="text-bone-3">Nobody</span> : 'Nodekeep'
  return (
    <>
      <span className="break-words">{containers.join(', ')}</span>
      {outdatedContainers.length > 0 && <Line mark="look">Old value</Line>}
    </>
  )
}

/** What has no time comes before everything else. */
const msOf = (time?: Timestamp) => (time ? timestampMs(time) : 0)

/** Where somebody changes a secret: next to the list that the button is in. */
function ChangeLink({ secret, app }: { secret: Secret; app?: string }) {
  const label = `Change ${subjectOf(secret)}`
  const { path, name } = secret
  if (app) return <ButtonLink word="Change" label={label} to="/apps/$name/settings/change-secret" params={{ name: app }} search={({ open }: { open?: string }) => ({ open, name })} resetScroll={false} />
  return <ButtonLink word="Change" label={label} to="/secrets/change" search={({ open, text, of }: { open?: string; text?: string; of?: 'apps' | 'platform' }) => ({ open, text, of, path, name })} resetScroll={false} />
}

/** The columns of a list with the secrets of all of some owners, or of one app. */
const columnsFor = (apps: Set<string>, app?: string): Column<Secret>[] => [
  {
    title: 'Secret',
    order: (a, b) => a.name.localeCompare(b.name),
    width: 250,
    cell: ({ name, description }) => (
      <>
        <span className="type-mono font-medium break-all">{name}</span>
        {description && <span className="second-line">{description}</span>}
      </>
    ),
  },
  ...(app
    ? []
    : [
        {
          title: 'Belongs to',
          order: (a, b) => a.owner.localeCompare(b.owner),
          stack: 'side',
          width: 140,
          cell: ({ path, owner }) =>
            apps.has(path) && isOfApp({ path }) ? (
              <Link to="/apps/$name/settings" params={{ name: appOf(path) }} hash="secrets" className="hover:underline">
                {owner}
              </Link>
            ) : (
              owner
            ),
        } satisfies Column<Secret>,
      ]),
  { title: 'Used by', rank: 2, width: 240, cell: (secret) => <UsedBy secret={secret} /> },
  { title: 'Last read', rank: 2, width: 240, order: (a, b) => msOf(a.readTime) - msOf(b.readTime), cell: (secret) => <span className="text-bone-2">{lastRead(secret)}</span> },
  { title: 'Changed', rank: 3, width: 130, order: (a, b) => msOf(a.changeTime) - msOf(b.changeTime), cell: ({ changeTime }) => changeTime && <span className="text-bone-2">{lately(changeTime)}</span> },
  {
    title: '',
    width: 120,
    cell: (secret) =>
      secret.editable && (
        <Actions>
          <ChangeLink secret={secret} app={app} />
        </Actions>
      ),
  },
]

/** The value as dots, until somebody asks for it. */
function useValueFact(secret: Secret, version: number | undefined): [string, ReactNode, ReactNode] {
  const { value, isPending, isCopied, show, hide, copy } = useSecretValue(secret, version)
  const subject = `of ${subjectOf(secret)}`
  return [
    'Value',
    value === undefined ? <span aria-label="Hidden">••••••••••••••••</span> : <code className="type-mono break-all whitespace-pre-wrap">{value}</code>,
    <>
      {value !== undefined && <span className="type-small text-bone-3 mr-2 max-md:hidden">Hides after 30 seconds. History notes it.</span>}
      {value === undefined ? <Button word="Show value" label={`Show value ${subject}`} disabled={isPending} onClick={() => void show()} /> : <Button word="Hide value" label={`Hide value ${subject}`} onClick={hide} />}
      <Button word={isCopied ? 'Copied' : 'Copy'} kind="link" label={`Copy the value ${subject}`} className="ml-2" disabled={isPending} onClick={() => void copy()} />
    </>,
  ]
}

/** Under which name each container has a secret. */
function UsedAs({ secret, uses }: { secret: Secret; uses: SecretUse[] }) {
  if (!isOfApp(secret)) return secret.editable ? `Nodekeep hands it to ${secret.containers[0] ?? secret.owner}.` : 'Nodekeep made it, and nobody else can change it.'
  if (uses.length === 0) return 'No container uses it yet.'
  return (
    <>
      {uses.map(({ container, variables }, index) => (
        <span key={container}>
          {index > 0 && ', '}
          {variables.map((variable, at) => (
            <span key={variable}>
              {at > 0 && ' and '}
              <code className="type-mono">{variable}</code>
            </span>
          ))}
          {variables.length > 0 && ' in '}
          {container}
        </span>
      ))}
      . {secret.editable ? afterChange(uses) : 'Only Nodekeep changes it.'}
    </>
  )
}

function versionFact(secret: Secret, { version, createTime, actor }: SecretVersion, index: number): [string, ReactNode, ReactNode] {
  const day = createTime ? dayInText(createTime) : ''
  return [
    index === 0 ? 'Versions' : '',
    <span key="version" className={`flex gap-3 ${index > 0 ? 'text-bone-2' : ''}`}>
      <span className="type-mono w-4 flex-none">{version}</span>
      <span>
        {index === 0 && day && 'since '}
        {day}
        {actor && `, by ${nameOf(actor)}`}
      </span>
    </span>,
    index === 0 ? (
      <Status mark="good">In use</Status>
    ) : (
      secret.editable && <ChangeButton word="Restore" kind="outlined" subject={`version ${version} of ${secret.name}`} change={{ case: 'restoreSecret', value: { path: secret.path, name: secret.name, version } }} />
    ),
  ]
}

function Opened({ data, secret, app }: { data: GetSecretResponse; secret: Secret; app?: string }) {
  const value = useValueFact(secret, data.versions[0]?.version)
  return (
    <>
      <Facts
        facts={[
          value,
          [
            'Path',
            <span key="path" className="type-mono break-all">{keyOfSecret(secret)}</span>,
            app && (
              <Link key="list" to="/secrets" search={{ open: keyOfSecret(secret) }} className="link">
                Show in Secrets
              </Link>
            ),
          ],
          ['Used as', <UsedAs key="use" secret={secret} uses={data.uses} />],
          ...data.versions.map((version, index) => versionFact(secret, version, index)),
          [
            'Read by',
            readersOf(data),
            <Link key="reads" to="/history" search={{ show: 'secrets', text: secret.owner }} className="link">
              Show in History
            </Link>,
          ],
        ]}
      />
      {secret.editable && (
        <RowContext value>
          <Slot className="-ml-2 flex">
            <ChangeButton word="Remove" kind="plain" subject={subjectOf(secret)} change={{ case: 'removeSecret', value: { path: secret.path, name: secret.name } }} />
          </Slot>
        </RowContext>
      )}
    </>
  )
}

function Detail({ secret: { path, name }, app }: { secret: Secret; app?: string }) {
  const loaded = useCall(['secret', path, name], (signal) => api.getSecret({ path, name }, { signal }), { topics: [Topic.SECRETS, Topic.WORKLOADS] })
  return <Load from={loaded}>{(data) => data.secret && <Opened data={data} secret={data.secret} app={app} />}</Load>
}

type SecretTableProps = Rows<Secret> & {
  owners: SecretOwner[]
  /** Only of this app, on its page. */
  app?: string
  empty: string
}

/** Secrets without their values. Each of them opens in place. */
export function SecretTable({ owners, app, empty, ...rows }: SecretTableProps) {
  return <Table label="Secrets" {...rows} rowKey={keyOfSecret} columns={columnsFor(new Set(owners.map(({ path }) => path)), app)} detail={{ of: (secret) => <Detail secret={secret} app={app} />, label: (secret) => subjectOf(secret) }} empty={empty} />
}

const parts = [
  { title: 'All', of: undefined },
  { title: 'Of your apps', of: 'apps' },
  { title: 'Of the platform', of: 'platform' },
] as const

function Secrets({ data: { secrets, owners } }: { data: ListSecretsResponse }) {
  const { text = '', of } = useSearch({ strict: false }) as { text?: string; of?: 'apps' | 'platform' }
  const show = useShow<{ text: string; of: 'apps' | 'platform' }>()
  const groups = [
    { key: 'apps', title: 'Of your apps', rows: secrets.filter(isOfApp) },
    { key: 'platform', title: 'Of the platform', rows: secrets.filter((secret) => !isOfApp(secret)) },
  ] as const
  const fits = finds(text)
  const isWanted = ({ name, owner, description, containers }: Secret) => fits(wordsOf(name, owner, description, ...containers))
  const shown = groups.filter(({ key }) => of === undefined || key === of).map((group) => ({ ...group, rows: group.rows.filter(isWanted) })).filter(({ rows }) => rows.length > 0)
  return (
    <>
      <Outdated secrets={secrets.filter(isOfApp)} />
      <div className="flex flex-col gap-2">
        <FilterRow>
          <SearchField title="Find a secret" value={text} onChange={(text) => show({ text: text || undefined })} />
          <Filters label="Show" filters={parts.map(({ title, of }) => ({ title, count: groups.reduce((sum, { key, rows }) => sum + (of === undefined || of === key ? rows.length : 0), 0) }))} chosen={parts.findIndex((part) => part.of === of)} onChoose={(index) => show({ of: parts[index]?.of })} />
        </FilterRow>
        <SecretTable owners={owners} groups={shown.map((group) => ({ ...group, note: group.rows.length }))} empty={text || of ? nothing : 'There are no secrets here yet.'} />
      </div>
    </>
  )
}

function summaryOf({ secrets, refusedReads }: ListSecretsResponse) {
  const all = `${count(secrets.length, 'secret')}, all in OpenBao.`
  if (refusedReads === undefined) return `${all} Its log cannot be read, so nobody knows who has read them.`
  if (refusedReads === 0) return `${all} No read was refused this week.`
  return (
    <>
      {all} OpenBao has refused {count(refusedReads, 'read')} this week.{' '}
      <Link to="/history" search={{ show: 'secrets', problems: true }} className="link">
        Show
      </Link>
    </>
  )
}

/** All secrets, each with its value, its versions, and who reads it. */
export function SecretsPage() {
  const secrets = useSecrets()
  const { data } = secrets
  const { open } = useSearch({ strict: false }) as { open?: string }
  const show = useShow<{ open: string }>()
  const isMissing = open !== undefined && data !== undefined && !data.secrets.some((secret) => keyOfSecret(secret) === open)
  // Whoever has just removed it knows that it is gone.
  const [seen, setSeen] = useState<string>()
  if (data && !isMissing && seen !== open) setSeen(open)
  const isRemoved = isMissing && seen === open
  useEffect(() => {
    if (isRemoved) show({ open: undefined })
  }, [isRemoved, show])
  return (
    <Page title="Secrets" text={data && summaryOf(data)} actions={<ButtonLink word="Add secret" to="/secrets/add" resetScroll={false} />}>
      {isMissing && !isRemoved && <Note mark="none" title="There is no such secret" />}
      <Load from={secrets}>{(data) => <Secrets data={data} />}</Load>
      <Outlet />
    </Page>
  )
}
