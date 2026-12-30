import { ChangeButton } from '../ui/action'
import { Note } from '../ui/parts'

export function RestartNode() {
  return <ChangeButton word="Restart" subject="the node" change={{ case: 'restartNode', value: {} }} />
}

/** Says what waits for a restart of the node, if anything does. */
export function RestartNote({ versions = [], rules = [] }: { versions?: string[]; rules?: string[] }) {
  if (versions.length === 0 && rules.length === 0) return null
  return (
    <Note tone="high" title="The node has to restart" action={<RestartNode />}>
      {versions.length > 0 && <p>It still uses older versions of {versions.join(', ')}. Until then, their vulnerabilities stay.</p>}
      {rules.length > 0 && <p>These rules only hold afterwards: {rules.join(', ')}.</p>}
    </Note>
  )
}
