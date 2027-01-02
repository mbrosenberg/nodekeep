import type { FormEvent } from 'react'
import type { App, SignOn } from '../gen/nodekeep/v1/app_pb'
import { Button, ButtonLink, ChangeButton } from '../ui/action'
import { CopyButton } from '../ui/copy-text'
import { useDraft } from '../ui/draft'
import { Fields, LinesField } from '../ui/form'
import { Facts, Item, Note, Section } from '../ui/parts'
import { usePropose } from '../ui/propose'
import { callbacksIn } from './callbacks'

export function CallbacksField({ value, onChange }: { value: string; onChange: (value: string) => void }) {
  return (
    <Fields>
      <LinesField
        title="Callbacks"
        value={value}
        onChange={onChange}
        placeholder="/auth/callback"
        hint="Where people come back to after the sign-in, one on each line. The documentation of the app often calls it “redirect URI”."
      />
    </Fields>
  )
}

function Variables({ app, signOn }: { app: App; signOn: SignOn }) {
  return (
    <Facts
      facts={signOn.variables.map(({ name, value }) => [
        name,
        <div key={name} className="flex flex-wrap items-center justify-between gap-x-5 gap-y-1 type-mono">
          {value || 'In OpenBao'}
          {value ? (
            <CopyButton text={value} label={name} />
          ) : (
            <ChangeButton word="Show value" subject={`of ${name}`} change={{ case: 'showSecret', value: { path: `apps/${app.name}`, name } }} />
          )}
        </div>,
      ])}
    />
  )
}

/** Lets an app sign people in with their account of Nodekeep. */
export function SingleSignOn({ app }: { app: App }) {
  const { signOn } = app
  const before = signOn?.callbacks.join('\n') ?? ''
  const { draft: { text }, change, savedBy } = useDraft('sign-on', { text: before })
  const propose = usePropose(undefined, savedBy)
  const callbacks = callbacksIn(text)
  const save = (event: FormEvent) => {
    event.preventDefault()
    propose.mutate({ case: 'setSignOn', value: { app: app.name, callbacks } })
  }
  const actions = signOn && (
    <>
      <ChangeButton word="Renew" subject={`the secret of ${app.title}`} change={{ case: 'renewSignOn', value: { app: app.name } }} />
      <ChangeButton word="Turn off" subject={`the single sign-on of ${app.title}`} change={{ case: 'removeSignOn', value: { app: app.name } }} />
    </>
  )
  return (
    <Section id="sign-on" title="Single sign-on" note="People sign in to the app with their account of Nodekeep" actions={actions}>
      {!signOn && app.routes.length === 0 ? (
        <Item title="It needs an address first" action={<ButtonLink word="Add address" to="/network/address" search={{ app: app.name }} />} />
      ) : (
        <form onSubmit={save} className="flex flex-col gap-3">
          {signOn && !signOn.used && (
            <Note mark="none" title={signOn.where ? 'Enter these values in the app' : 'The app gets these values when its compose.yaml uses them'}>
              {signOn.where || `Write ${signOn.variables.map(({ name }) => `\${${name}}`).join(', ')} where the app expects them, or enter the values in the settings of the app.`}
            </Note>
          )}
          {signOn && <Variables app={app} signOn={signOn} />}
          <CallbacksField value={text} onChange={(text) => change({ text })} />
          {(!signOn || text !== before) && (
            <div className="flex gap-2">
              <Button word={signOn ? 'Save' : 'Turn on'} label={signOn ? 'Save the callbacks' : 'Turn on the single sign-on'} submit disabled={callbacks.length === 0} busy={propose.isPending} />
            </div>
          )}
        </form>
      )}
    </Section>
  )
}
