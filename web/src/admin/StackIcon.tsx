import { Icon } from '../components/Icon'
import type { Stack } from '../lib/containers'
import { iconColors } from '../lib/tones'

export function StackIcon({ stack }: { stack: Stack }) {
  return (
    <span className={`grid size-[34px] shrink-0 place-items-center rounded-[10px] ${iconColors(stack.icon)}`}>
      <Icon name={stack.icon ?? 'app'} />
    </span>
  )
}
