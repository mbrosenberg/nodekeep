import { type LinkProps, useParams, useSearch } from '@tanstack/react-router'
import type { SecretOwner } from '../gen/nodekeep/v1/secret_pb'
import { useDraft } from '../ui/draft'
import { Choice, Fields, SelectField, TextField, Toggle } from '../ui/form'
import { listOf } from '../ui/format'
import { LoadInPanel, PanelForm } from '../ui/panel-form'
import { useForm } from '../ui/propose'
import { parseEnv } from './env-file'
import { isOfApp, keyOfSecret } from './secret-texts'
import { useSecret, useSecrets } from './use-secrets'

const ways = [
  { value: 'own', title: 'I have a value', text: 'Paste it once. After that, the history lists everyone who sees it.' },
  { value: 'random', title: 'Nodekeep makes one', text: 'Long and random. Nobody has to see it.' },
  { value: 'file', title: 'Take many from an .env file', text: 'Each line becomes a secret. Nodekeep does not keep the file.' },
] as const

type Way = (typeof ways)[number]['value']

interface Asked {
  path?: string
  name?: string
}

/** Where the form was opened: on the page of an app, or in the list of all secrets. */
function useParent(open?: string): LinkProps {
  const { name } = useParams({ strict: false }) as { name?: string }
  return name ? { to: '/apps/$name/settings', params: { name }, search: { open }, hash: 'secrets' } : { to: '/secrets', search: { open } }
}

export function AddSecret() {
  const { path, name }: Asked = useSearch({ strict: false })
  const { name: app } = useParams({ strict: false }) as { name?: string }
  const own = app && `apps/${app}`
  return (
    <LoadInPanel title="Add secret" next={useParent()} from={useSecrets()}>
      {({ owners }) => <SecretForm key={`${path} ${name}`} owners={own ? owners.filter((owner) => owner.path === own) : owners} initial={own || path} name={name} />}
    </LoadInPanel>
  )
}

function SecretForm({ owners, initial, name: asked }: { owners: SecretOwner[]; initial?: string; name?: string }) {
  const { draft, change, savedBy, failed } = useDraft('secret', { path: initial, name: asked ?? '', way: 'own' as Way, value: '', file: '' })
  const { name, way, value, file } = draft
  const form = useForm(useParent(), { savedBy, failed }, 'Add secret')
  // The list can still change, and the form shows the first of it.
  const owner = owners.find(({ path }) => path === draft.path) ?? owners[0]
  const path = owner?.path ?? ''
  const fixed = owner?.only
  const chosen: Way = fixed ? 'own' : way
  const many = parseEnv(file)
  const values = chosen === 'file' ? many : [{ name: fixed || name.trim(), value: chosen === 'random' ? '' : value }]
  const ready = values.length > 0 && values.every((entry) => entry.name) && (chosen !== 'own' || value !== '')
  return (
    <PanelForm title="Add secret" form={form} disabled={!ready} onSubmit={() => form.propose.mutate({ case: 'setSecrets', value: { path, values } })}>
      <Fields>
        {owners.length > 1 && <SelectField title="Belongs to" value={path} onChange={(path) => change({ path })} options={owners.map((owner) => [owner.path, owner.title])} />}
        {!fixed && chosen !== 'file' && <TextField title="Name" value={name} onChange={(name) => change({ name })} placeholder="DB_PASSWORD" hint="As the app expects it" required />}
      </Fields>
      {!fixed && <Choice label="Value" options={[...ways]} value={way} onChange={(way) => change({ way })} />}
      {chosen === 'own' && (
        <Fields>
          <TextField title="Value" value={value} onChange={(value) => change({ value })} secret required />
        </Fields>
      )}
      {chosen === 'file' && (
        <div className="flex flex-wrap items-center gap-4">
          <label className="flex-1">
            <span className="block pb-2">File</span>
            <input type="file" onChange={(event) => void event.target.files?.[0]?.text().then((file) => change({ file }))} />
          </label>
          {file && <p className="text-bone-3 basis-full break-all">{many.map((entry) => entry.name).join(', ') || 'There is no line such as NAME=value in this file.'}</p>}
        </div>
      )}
    </PanelForm>
  )
}

/** Gives a secret another value. */
export function ChangeSecret() {
  const { path: asked = '', name = '' }: Asked = useSearch({ strict: false })
  const { name: app } = useParams({ strict: false }) as { name?: string }
  // On the page of an app, no link can lead to the secret of something else.
  const path = app ? `apps/${app}` : asked
  const { secret, uses = [] } = useSecret(path, name).data ?? {}
  const { draft, change, savedBy, failed } = useDraft(`value of ${path}/${name}`, { way: 'own' as 'own' | 'random', value: '', now: true })
  const { way, value, now } = draft
  // The password of a database changes at once, and nobody could sign in with the old one.
  const mayWait = uses.length > 0 && !uses.some(({ setsPassword }) => setsPassword)
  const form = useForm(useParent(keyOfSecret({ path, name })), { savedBy, failed })
  const save = () => form.propose.mutate({ case: 'setSecrets', value: { path, values: [{ name, value: way === 'random' ? '' : value }], later: mayWait && !now } })
  return (
    <PanelForm title={secret ? `Change ${name} of ${secret.owner}` : `Change ${name}`} form={form} disabled={way === 'own' && !value} onSubmit={save}>
      {/* Nodekeep cannot make up what someone else gives out. */}
      {isOfApp({ path }) && <Choice label="New value" options={[ways[0], ways[1]]} value={way} onChange={(way) => change({ way })} />}
      {way === 'own' && <TextField title="New value" value={value} onChange={(value) => change({ value })} secret required />}
      {mayWait && <Toggle title={`Restart ${listOf(uses.map(({ container }) => container))} now`} text="Until the restart, the old value stays in use." checked={now} onChange={(now) => change({ now })} />}
    </PanelForm>
  )
}
