import { type ReactNode, useState } from 'react'
import { type PlaybookVariable, VariableKind } from '../gen/nodekeep/v1/automation_pb'
import { ChoiceOfMany, Fields, LinesField, SelectField, TextField } from '../ui/form'
import { count } from '../ui/format'
import { truthOf } from './variable-values'

interface VariableFieldsProps {
  variables: PlaybookVariable[]
  values: Record<string, string>
  onChange: (values: Record<string, string>) => void
  apps: { name: string; title: string }[]
}

interface VariableFieldProps {
  variable: PlaybookVariable
  value: string
  onChange: (value: string) => void
  apps: VariableFieldsProps['apps']
}

const Name = ({ children }: { children: string }) => <span className="type-mono-small">{children}</span>

// It has a space, so it is the name of no app.
const another = 'another value'

/** What helps to fill in a value: how the playbook calls it, and what it has there itself. */
function hintOf({ name, title, value, hint, kind }: PlaybookVariable, apps: VariableFieldsProps['apps']): ReactNode {
  if (hint) return hint
  const own = value && value.length < 40 && !value.includes('\n') ? ` The playbook says ${value}.` : ''
  if (kind === VariableKind.APP) return <><Name>{name}</Name>, from the list of your {count(apps.length, 'app')}.{own}</>
  if (kind === VariableKind.APPS) return <><Name>{name}</Name>, with a space in between.{own}</>
  return (title !== name || own) && <><Name>{name}</Name>.{own}</>
}

function VariableField({ variable, value, onChange, apps }: VariableFieldProps) {
  const { title, value: own, kind, required, onlyApps } = variable
  const hint = hintOf(variable, apps)
  // In a playbook that somebody has written, a variable called app can mean something else.
  const [wantsText, setWantsText] = useState(false)
  const isText = !onlyApps && (wantsText || ((value || own) !== '' && apps.every(({ name }) => name !== (value || own))))
  const type = (value: string) => {
    setWantsText(true)
    onChange(value)
  }
  const names = value.split(/\s+/).filter(Boolean)
  // An app that is gone stays in the list as long as the value names it.
  const choices = [...apps, ...names.filter((name) => apps.every((app) => app.name !== name)).map((name) => ({ name, title: `${name}, which is not here any more` }))]
  const text = <TextField title={title} required={required} value={value} placeholder={own} onChange={type} hint={hint} suggestions={kind === VariableKind.APP ? apps.map(({ name }) => name) : undefined} />
  switch (kind) {
    case VariableKind.APP:
      if (isText) return text
      return (
        <SelectField
          title={title}
          required={required}
          value={value}
          onChange={(value) => (value === another ? setWantsText(true) : onChange(value))}
          hint={hint}
          options={[['', own ? `As in the playbook: ${own}` : 'Choose an app'], ...choices.map((app): [string, string] => [app.name, app.title]), ...(onlyApps ? [] : [[another, 'Another value'] as [string, string]])]}
        />
      )
    case VariableKind.APPS: {
      if (!onlyApps) return text
      // Whoever chooses one more wants it after the others.
      const choose = (wanted: string[]) => onChange([...names.filter((name) => wanted.includes(name)), ...wanted.filter((name) => !names.includes(name))].join(' '))
      return (
        <div className="col-span-full">
          <p className="type-small text-bone-2 font-semibold">{title}</p>
          <p className="type-small text-bone-3 mt-1.5">{hint} Their order is the one in which you choose them.</p>
          <ChoiceOfMany title={title} chosen={names} onChange={choose} options={choices.map((app) => ({ value: app.name, title: app.title, text: names.includes(app.name) ? `Number ${names.indexOf(app.name) + 1}` : undefined }))} />
        </div>
      )
    }
    case VariableKind.LINES:
      return (
        <div className="col-span-full">
          <LinesField title={title} required={required} value={value} placeholder={own} onChange={onChange} hint={hint} />
        </div>
      )
    case VariableKind.SWITCH: {
      const isOn = truthOf(own) === true
      const wanted = truthOf(value)
      if (value && wanted === undefined) return text
      return <SelectField title={title} value={wanted === undefined || wanted === isOn ? '' : String(wanted)} onChange={onChange} hint={hint} options={[['', `${isOn ? 'Yes' : 'No'}, as in the playbook`], [String(!isOn), isOn ? 'No' : 'Yes']]} />
    }
    default:
      return text
  }
}

/** Values for the variables of a playbook. An empty field leaves the value of the playbook. */
export function VariableFields({ variables, values, onChange, apps }: VariableFieldsProps) {
  if (variables.length === 0) return null
  return (
    <Fields>
      {variables.map((variable) => (
        <VariableField
          key={variable.name}
          variable={variable}
          value={values[variable.name] ?? ''}
          onChange={(text) => onChange(Object.fromEntries(Object.entries({ ...values, [variable.name]: text }).filter(([, value]) => value !== '')))}
          apps={apps}
        />
      ))}
    </Fields>
  )
}
