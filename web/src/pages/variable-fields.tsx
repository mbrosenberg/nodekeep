import type { ReactNode } from 'react'
import { type PlaybookVariable, VariableKind } from '../gen/nodekeep/v1/automation_pb'
import { ChoiceOfMany, Fields, LinesField, SelectField, TextField } from '../ui/form'
import { count } from '../ui/format'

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

/** What helps to fill in a value: how the playbook calls it, and what it has there itself. */
function hintOf({ name, title, value, hint, kind }: PlaybookVariable, apps: VariableFieldsProps['apps']): ReactNode {
  if (hint) return hint
  const own = value && value.length < 40 && !value.includes('\n') ? ` The playbook says ${value}.` : ''
  if (kind === VariableKind.APP) return <><Name>{name}</Name>, from the list of your {count(apps.length, 'app')}.{own}</>
  return (title !== name || own) && <><Name>{name}</Name>.{own}</>
}

function VariableField({ variable, value, onChange, apps }: VariableFieldProps) {
  const { title, value: own, kind, required } = variable
  const hint = hintOf(variable, apps)
  switch (kind) {
    case VariableKind.APP:
      return <SelectField title={title} required={required} value={value} onChange={onChange} hint={hint} options={[['', own ? `As in the playbook: ${own}` : 'Choose an app'], ...apps.map((app): [string, string] => [app.name, app.title])]} />
    case VariableKind.APPS: {
      const chosen = value.split(/\s+/).filter(Boolean)
      // Whoever chooses one more wants it after the others.
      const choose = (names: string[]) => onChange([...chosen.filter((name) => names.includes(name)), ...names.filter((name) => !chosen.includes(name))].join(' '))
      return (
        <div className="col-span-full">
          <p className="type-small text-bone-2 font-semibold">{title}</p>
          <p className="type-small text-bone-3 mt-1.5">{hint} Their order is the one in which you choose them.</p>
          <ChoiceOfMany title={title} chosen={chosen} onChange={choose} options={apps.map((app) => ({ value: app.name, title: app.title, text: chosen.includes(app.name) ? `Number ${chosen.indexOf(app.name) + 1}` : undefined }))} />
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
      const isOn = /^(true|yes|on)$/i.test(own)
      return <SelectField title={title} value={value} onChange={onChange} hint={hint} options={[['', `${isOn ? 'Yes' : 'No'}, as in the playbook`], [String(!isOn), isOn ? 'No' : 'Yes']]} />
    }
    default:
      return <TextField title={title} required={required} value={value} placeholder={own} onChange={onChange} hint={hint} />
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
