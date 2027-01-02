import { Link, Outlet } from '@tanstack/react-router'
import { type ReactNode, useState } from 'react'
import { api, Topic, useCall } from '../api'
import type { App, AppService, VariableUse } from '../gen/nodekeep/v1/app_pb'
import type { Secret } from '../gen/nodekeep/v1/secret_pb'
import type { Workload } from '../gen/nodekeep/v1/workload_pb'
import { ButtonLink, ChangeButton } from '../ui/action'
import { Toggle } from '../ui/form'
import { bytes, count, dayInText, nameOf, onDay, when } from '../ui/format'
import { Facts, Line, LongName, Rows, Section } from '../ui/parts'
import { Switch } from '../ui/switch'
import { type Column, Table } from '../ui/table'
import { AppPage } from './app-page'
import { mainFirst } from './app-row'
import { keyOfSecret } from './secret-texts'
import { Outdated, SecretTable } from './secrets'
import { useSecrets } from './use-secrets'
import { Warnings } from './warnings'

/** What somebody has set for an app: where it comes from, its values and secrets, and its compose.yaml. */
export function AppSettingsPage() {
  return (
    <AppPage tab="Settings">
      {({ app, workload }) => (
        <>
          <Source app={app} />
          <Values app={app} workload={workload} />
          <Secrets app={app} />
          <Compose app={app} />
          <RemoveApp app={app} />
          <Outlet />
        </>
      )}
    </AppPage>
  )
}

function Source({ app: { name, title, source } }: { app: App }) {
  const change = <ButtonLink word="Change" label={`Change the source of ${title}`} to="/apps/$name/settings/source" params={{ name }} resetScroll={false} />
  const follows: [string, ReactNode] = ['Follows', 'The newest version that does not change the first number, if there is one.']
  if (!source) {
    return (
      <Section title="Source" actions={change}>
        <Facts facts={[['Repository', 'None. Somebody has written its compose.yaml here.'], follows]} />
      </Section>
    )
  }
  const { repository, ref, file, releases } = source
  return (
    <Section title="Source" actions={change}>
      <Facts
        facts={[
          [
            'Repository',
            <>
              <a href={`https://github.com/${repository}`} target="_blank" rel="noreferrer" className="link type-mono">
                {repository}
              </a>
              {ref && (
                <>
                  , {file && (releases ? 'release ' : 'branch ')}
                  <span className="type-mono">{ref}</span>
                </>
              )}
            </>,
          ],
          ...(file ? [['File', <span key="file" className="type-mono">{file}</span>] satisfies [string, ReactNode]] : []),
          follows,
        ]}
      />
    </Section>
  )
}

interface Value {
  name: string
  /** What a container calls it is for a machine. */
  isVariable: boolean
  value: ReactNode
}

/** What a container gets for a variable with one of the app in it. Of a secret, it only says which one it is, and since when. */
function valueOfUse({ name, text, variables }: VariableUse, secrets: Secret[], owner: string): ReactNode {
  const used = secrets.filter((secret) => secret.path === `apps/${owner}` && variables.includes(secret.name))
  const linkTo = (secret: Secret) => ({ to: '/apps/$name/settings', params: { name: owner }, search: { open: keyOfSecret(secret) }, hash: 'secrets' }) as const
  const [only] = used
  if (only && (text === `\${${only.name}}` || text === `$${only.name}`)) {
    return only.name === name ? (
      <Link {...linkTo(only)} className="link target">
        A secret{only.changeTime && `, changed ${dayInText(only.changeTime)}`}
      </Link>
    ) : (
      <Link {...linkTo(only)} className="link target">
        The secret <span className="type-mono">{only.name}</span>
      </Link>
    )
  }
  return (
    <>
      <span className="type-mono text-bone-2 break-words">{text}</span>
      {used.length > 0 && (
        <span className="second-line">
          With {used.length === 1 ? 'the secret' : 'the secrets'}
          {used.map((secret) => (
            <Link key={secret.name} {...linkTo(secret)} className="link type-mono-small ml-1.5">
              {secret.name}
            </Link>
          ))}
        </span>
      )}
    </>
  )
}

const valueColumns: Column<Value>[] = [
  { title: 'Name', width: 336, cell: ({ name, isVariable }) => (isVariable ? <span className="type-mono break-all">{name}</span> : name) },
  { title: 'Value', stack: 'line', width: 784, cell: ({ value }) => value },
]

function Values({ app: { name, title, composition }, workload }: { app: App; workload?: Workload }) {
  const secrets = useSecrets().data?.secrets ?? []
  const services = mainFirst(composition?.services ?? [], workload, ({ container }) => container)
  const valuesOf = ({ memoryLimitBytes, settings, variableUses }: AppService): Value[] => [
    { name: 'Memory limit', isVariable: false, value: memoryLimitBytes > 0n ? bytes(memoryLimitBytes) : <span className="text-bone-3">None</span> },
    ...settings.map(({ name, value }) => ({ name, isVariable: true, value: value ? <span className="break-words">{value}</span> : <span className="text-bone-3">Empty</span> })),
    ...variableUses.map((use) => ({ name: use.name, isVariable: true, value: valueOfUse(use, secrets, name) })),
  ]
  return (
    <Section title="Values" note="Values with a secret are in Secrets" actions={services.length > 0 && <ButtonLink word="Change" label={`Change the values of ${title}`} to="/apps/$name/settings/values" params={{ name }} resetScroll={false} />}>
      <Table
        compact
        label="Values"
        columns={valueColumns}
        groups={services.map((service) => {
          const rows = valuesOf(service)
          return { key: service.name, title: service.container, note: count(rows.length, 'value'), rows }
        })}
        rowKey={({ name }) => name}
        empty="Nodekeep cannot read its compose.yaml."
      />
    </Section>
  )
}

function Secrets({ app: { name, title, composition } }: { app: App }) {
  const data = useSecrets().data
  const own = data?.secrets.filter(({ path }) => path === `apps/${name}`)
  return (
    <Section id="secrets" title="Secrets" note={own && own.length > 0 && `${own.length}, in OpenBao`} actions={<ButtonLink word="Add secret" to="/apps/$name/settings/add-secret" params={{ name }} resetScroll={false} />}>
      <Outdated secrets={own ?? []} />
      <SecretTable app={name} owners={data?.owners ?? []} rows={own} empty={`${title} has no secrets.`} />
      <Access app={name} title={title} composed={composition?.services ?? []} />
    </Section>
  )
}

/** Which containers of an app may ask OpenBao for its secrets themselves. */
function Access({ app, title, composed }: { app: string; title: string; composed: AppService[] }) {
  const { data } = useCall(['secret-access', app], (signal) => api.getSecretAccess({ app }, { signal }), { topics: [Topic.SECRETS, Topic.WORKLOADS] })
  const access = data?.access
  if (!access) return null
  const { services, availableServices, canWrite, lastReadTime } = access
  // A service can have left the compose.yaml, and its access does not end by that.
  const all = [...availableServices, ...services.filter((service) => !availableServices.includes(service))]
  if (all.length === 0) return null
  return (
    <div id="access" className="flex flex-col">
      <Rows>
        {all.map((name) => (
          <SwitchRow
            key={name}
            title={`${composed.find((service) => service.name === name)?.container ?? name} reads OpenBao itself`}
            text={!availableServices.includes(name) && 'It is not in the compose.yaml any more.'}
            on={services.includes(name)}
            change={(on) => ({ case: 'setSecretAccess', value: { app, only: { case: 'service', value: { name, on } } } })}
          />
        ))}
        {services.length > 0 && <SwitchRow title={`${title} may change its secrets too`} on={canWrite} change={(on) => ({ case: 'setSecretAccess', value: { app, only: { case: 'write', value: on } } })} />}
      </Rows>
      <p className="type-small text-bone-3 flex flex-wrap items-center justify-between gap-x-5 gap-y-2 pt-2.5">
        <span>
          Only for an app that is written for it. It sees the secrets of {title} only.{lastReadTime && ` Last read ${when(lastReadTime)}.`}
        </span>
        {services.length > 0 && <ChangeButton word="Renew" subject={`the access of ${title}`} change={{ case: 'renewAccess', value: { app } }} />}
      </p>
    </div>
  )
}

function SwitchRow({ title, text, on, change }: { title: string; text?: ReactNode; on: boolean; change: Parameters<typeof Switch>[0]['change'] }) {
  return (
    <div className="flex min-h-10 items-center justify-between gap-x-5">
      <span className="min-w-0 break-words">
        {title}
        {text && <span className="second-line">{text}</span>}
      </span>
      <Switch label={title} on={on} change={change} />
    </div>
  )
}

function Compose({ app: { name, title, compose, composition, versionTime, versionActor } }: { app: App }) {
  const missing = composition?.variables.filter(({ hasValue }) => !hasValue) ?? []
  const warnings = composition?.warnings ?? []
  return (
    <Section title="compose.yaml" actions={<ButtonLink word="Change" label={`Change the compose.yaml of ${title}`} to="/apps/$name/compose" params={{ name }} />}>
      <p>
        {count(compose.trimEnd().split('\n').length, 'line')}
        {versionTime && `, saved ${onDay(versionTime).replace(/^on /, '')} by ${nameOf(versionActor)}`}.
      </p>
      {missing.length + warnings.length > 0 && (
        <Rows>
          {missing.map(({ name: variable, signOn }) => (
            <Line key={variable} mark="look" className="py-2.5">
              <LongName>{variable}</LongName> has no value yet.{' '}
              {signOn ? (
                <Link to="/apps/$name/network" params={{ name }} hash="sign-on" className="link">
                  Turn on the single sign-on
                </Link>
              ) : (
                <Link to="/apps/$name/settings/add-secret" params={{ name }} search={{ name: variable }} resetScroll={false} className="link">
                  Add it
                </Link>
              )}
            </Line>
          ))}
          <Warnings warnings={warnings} />
        </Rows>
      )}
    </Section>
  )
}

function RemoveApp({ app: { name, title } }: { app: App }) {
  const [data, setData] = useState(false)
  return (
    <Section title="Remove">
      <p className="text-bone-2 max-w-3xl">Stops {title} and removes its containers and its address. Its data and secrets stay, and an app with the same name uses them again.</p>
      <Toggle title="Also remove its data and secrets" text="Nodekeep keeps them for 7 days, then they are gone." checked={data} onChange={setData} />
      <div className="flex">
        <ChangeButton word="Remove" subject={title} change={{ case: 'removeApp', value: { name, deleteData: data } }} then={{ to: { to: '/apps' } }} />
      </div>
    </Section>
  )
}
