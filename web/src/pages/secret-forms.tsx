import { useSearch } from '@tanstack/react-router'
import type { SecretOwner } from '../gen/nodekeep/v1/secret_pb'
import { useDraft } from '../ui/draft'
import { Choice, Fields, SelectField, TextField } from '../ui/form'
import { PanelForm } from '../ui/panel-form'
import { useForm } from '../ui/propose'
import { parseEnv } from './env-file'
import { isOfApp, keyOfSecret } from './secret-texts'
import { useSecrets } from './use-secrets'

const ways = [
  { value: 'own', title: 'I have a value', text: 'Paste it once. After that, the history lists everyone who sees it.' },
  { value: 'random', title: 'Nodekeep makes one', text: 'Long and random. Nobody has to see it.' },
  { value: 'file', title: 'Take many from an .env file', text: 'Each line becomes a secret. Nodekeep does not keep the file.' },
] as const

type Way = (typeof ways)[number]['value']

export function AddSecret() {
  const { path, name } = useSearch({ from: '/secrets/add' })
  const secrets = useSecrets().data
  return secrets && <SecretForm key={`${path} ${name}`} owners={secrets.owners} initial={path} name={name} />
}

function SecretForm({ owners, initial, name: asked }: { owners: SecretOwner[]; initial?: string; name?: string }) {
  const { draft, change, savedBy, failed } = useDraft('secret', { path: initial, name: asked ?? '', way: 'own' as Way, value: '', file: '' })
  const { name, way, value, file } = draft
  const form = useForm({ to: '/secrets' }, { savedBy, failed }, 'Add secret')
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
        <SelectField title="Belongs to" value={path} onChange={(path) => change({ path })} options={owners.map((owner) => [owner.path, owner.title])} />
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
  const { path, name } = useSearch({ from: '/secrets/change' })
  const { draft, change, savedBy, failed } = useDraft(`value of ${path}/${name}`, { way: 'own' as 'own' | 'random', value: '' })
  const { way, value } = draft
  const form = useForm({ to: '/secrets', search: { open: keyOfSecret({ path, name }) } }, { savedBy, failed })
  const save = () => form.propose.mutate({ case: 'setSecrets', value: { path, values: [{ name, value: way === 'random' ? '' : value }] } })
  return (
    <PanelForm title={`Change ${name}`} form={form} disabled={way === 'own' && !value} onSubmit={save}>
      {/* Nodekeep cannot make up what someone else gives out. */}
      {isOfApp({ path }) && <Choice label="New value" options={[ways[0], ways[1]]} value={way} onChange={(way) => change({ way })} />}
      {way === 'own' && <TextField title="New value" value={value} onChange={(value) => change({ value })} secret required />}
    </PanelForm>
  )
}
