import type { LauncherTile } from '../api/client'
import { Icon } from '../components/Icon'
import { iconColors } from '../lib/tones'

/** Icon of the launcher application that a stack belongs to, or a generic one. */
export function AppIcon({ tile }: { tile: LauncherTile | undefined }) {
  return (
    <span className={`grid size-[34px] shrink-0 place-items-center rounded-[10px] ${iconColors(tile?.icon)}`}>
      <Icon name={tile?.icon ?? 'app'} />
    </span>
  )
}
