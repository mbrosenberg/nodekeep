import { type PlaybookVariable, VariableKind } from '../gen/nodekeep/v1/automation_pb'
import { Facts } from '../ui/parts'

interface ValuesProps {
  variables: PlaybookVariable[]
  values: Record<string, string>
  apps: { name: string; title: string }[]
}

/** With which values a playbook runs. */
export function Values({ variables, values, apps }: ValuesProps) {
  const titleOf = (name: string) => apps.find((app) => app.name === name)?.title
  return (
    <Facts
      facts={variables.map(({ name, title, kind, value }) => {
        const shown = values[name] || value
        const names = kind === VariableKind.APP || kind === VariableKind.APPS ? shown.split(/\s+/).filter(Boolean) : []
        const isApps = names.length > 0 && names.every(titleOf)
        return [
          title,
          <span key={name} className={isApps ? '' : 'type-mono break-words whitespace-pre-wrap'}>
            {isApps ? names.map(titleOf).join(', ') : shown || <span className="text-bone-3">none</span>}
          </span>,
        ]
      })}
    />
  )
}
