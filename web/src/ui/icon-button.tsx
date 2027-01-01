import type { ComponentProps } from 'react'
import { Icon, type IconName } from './icons'

interface IconButtonProps extends Omit<ComponentProps<'button'>, 'children' | 'type'> {
  icon: IconName
  /** What it does, for people who only point at it. */
  title: string
}

/** A button without space for its word. */
export function IconButton({ icon, className = '', ...button }: IconButtonProps) {
  return (
    <button
      type="button"
      {...button}
      className={`text-bone-2 not-disabled:hover:bg-ground-3 not-disabled:active:bg-ground-2 disabled:text-bone-4 inline-flex size-7 flex-none items-center justify-center rounded-md max-md:size-10 ${className}`}
    >
      <Icon name={icon} />
    </button>
  )
}
