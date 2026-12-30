import type { PlaybookVariable } from '../gen/nodekeep/v1/automation_pb'
import { Fields, TextField } from '../ui/form'

/** Other values for the variables of a playbook. An empty field leaves the value of the playbook. */
export function VariableFields({ variables, values, onChange }: { variables: PlaybookVariable[]; values: Record<string, string>; onChange: (values: Record<string, string>) => void }) {
  if (variables.length === 0) return null
  return (
    <Fields>
      {variables.map(({ name, value }) => (
        <TextField
          key={name}
          title={name}
          value={values[name] ?? ''}
          placeholder={value}
          onChange={(text) => onChange(Object.fromEntries(Object.entries({ ...values, [name]: text }).filter(([, value]) => value !== '')))}
        />
      ))}
    </Fields>
  )
}
