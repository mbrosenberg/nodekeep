import { type FormEvent, type ReactNode, useState } from 'react'
import type { App, SignOn } from '../gen/nodekeep/v1/app_pb'
import { Button, ButtonLink, ChangeButton } from '../ui/action'
import { CopyButton } from '../ui/copy-text'
import { Fields, LinesField } from '../ui/form'
import { Item, Lines, Note, Section } from '../ui/parts'
import { usePropose } from '../ui/propose'
import { callbacksIn, signOnVariables } from './callbacks'

export function CallbacksField({ value, onChange, required }: { value: string; onChange: (value: string) => void; required?: boolean }) {
  return (
    <Fields>
      <LinesField
        title="Callbacks"
        value={value}
        onChange={onChange}
        placeholder="/auth/callback"
        hint="Where people come back to after the sign-in, one on each line. The documentation of the app often calls it “redirect URI”."
        required={required}
      />
    </Fields>
  )
}

function Variable({ name, value, children }: { name: string; value?: string; children: ReactNode }) {
  return (
    <div className="flex flex-wrap items-center gap-x-5 gap-y-1 px-4 py-2">
      <span className="text-muted basis-44">{name}</span>
      <span className="min-w-0 flex-1 basis-52 break-all">{value}</span>
      {children}
    </div>
  )
}

function Variables({ app, signOn }: { app: App; signOn: SignOn }) {
  return (
    <Lines>
      {signOn.variables.map(({ name, value }) => (
        <Variable key={name} name={name} value={value}>
          <CopyButton text={value} label={name} />
        </Variable>
      ))}
      <Variable name="OIDC_CLIENT_SECRET" value="In OpenBao">
        <ChangeButton word="Show value" subject="of OIDC_CLIENT_SECRET" change={{ case: 'showSecret', value: { path: `apps/${app.name}`, name: 'OIDC_CLIENT_SECRET' } }} />
      </Variable>
    </Lines>
  )
}

/** Lets an app sign people in with their account of Nodekeep. */
export function SingleSignOn({ app }: { app: App }) {
  const { signOn } = app
  const before = signOn?.callbacks.join('\n') ?? ''
  const [text, setText] = useState(before)
  const propose = usePropose()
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
    <Section title="Single sign-on" note="People sign in to the app with their account of Nodekeep" actions={actions}>
      {!signOn && app.routes.length === 0 ? (
        <Item title="It needs an address first" action={<ButtonLink word="Add address" to="/routing/address" search={{ app: app.name }} />} />
      ) : (
        <form onSubmit={save} className="flex flex-col gap-3">
          {signOn && !signOn.used && (
            <Note tone="calm" title="The app gets these values when its compose.yaml uses them">
              Write {signOnVariables.map((name) => `\${${name}}`).join(', ')} where the app expects them, or enter the values in the settings of the app.
            </Note>
          )}
          {signOn && <Variables app={app} signOn={signOn} />}
          <CallbacksField value={text} onChange={setText} required />
          {(!signOn || text !== before) && (
            <div className="flex gap-3">
              <Button word={signOn ? 'Save' : 'Turn on'} label={signOn ? 'Save the callbacks' : 'Turn on the single sign-on'} submit disabled={callbacks.length === 0 || propose.isPending} />
            </div>
          )}
        </form>
      )}
    </Section>
  )
}
