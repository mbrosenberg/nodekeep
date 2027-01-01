import { ChangeButton } from '../ui/action'
import { Note } from '../ui/parts'
import { useNode } from './use-node'

export function RestartNode() {
  return <ChangeButton word="Restart" subject="the node" change={{ case: 'restartNode', value: {} }} />
}

/** Says what waits for a restart of the node, if anything does. */
export function RestartNote({ inline }: { inline?: boolean }) {
  const node = useNode().data
  const versions = node?.restartFor ?? []
  const rules = node?.restartForRules ?? []
  if (versions.length === 0 && rules.length === 0) return null
  return (
    <Note inline={inline} mark="look" title="The node has to restart" action={<RestartNode />}>
      {versions.length > 0 && `It still uses older versions of ${versions.join(', ')}. Until then, their vulnerabilities stay. `}
      {rules.length > 0 && `These rules only hold afterwards: ${rules.join(', ')}.`}
    </Note>
  )
}
