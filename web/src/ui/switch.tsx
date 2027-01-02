import type { Change } from '../api'
import { usePropose } from './propose'
import { Slot } from './action'

interface SwitchProps {
  /** What it turns on and off. */
  label: string
  on: boolean
  /** What makes it on or off. */
  change: (on: boolean) => Change
}

function Lever({ label, on, change }: SwitchProps) {
  const propose = usePropose(undefined, undefined, on ? 'Turn off' : 'Turn on')
  return (
    <button type="button" role="switch" aria-checked={on} aria-label={label} aria-disabled={propose.isPending || undefined} onClick={() => !propose.isPending && propose.mutate(change(!on))} className="group type-cell inline-flex min-h-7 md:-my-1 items-center gap-2 max-md:min-h-10">
      <span className={`flex h-[18px] w-8 rounded-sm border p-px ${on ? 'border-bone-1 bg-bone-1 justify-end' : 'border-edge group-hover:bg-ground-3'}`}>
        <span className={`w-3.5 rounded-xs ${on ? 'bg-ground-1' : 'bg-ash'}`} />
      </span>
      <span className={on ? '' : 'text-bone-2'}>{on ? 'On' : 'Off'}</span>
    </button>
  )
}

/** Something that is either on or off. It changes at once, and leaves the way back in its place. */
export function Switch(props: SwitchProps) {
  return (
    <Slot className="flex items-center">
      <Lever {...props} />
    </Slot>
  )
}
