import logoMark from '../../../assets/logo-mark.svg'
import { Link } from './Link'

/** The logo and the name. With short, small screens have room for the logo only. */
export function Brand({ short = false }: { short?: boolean }) {
  return (
    <Link href="/" className="flex touch-target shrink-0 items-center gap-2.5 rounded-lg text-base font-bold tracking-[-0.015em]">
      <img src={logoMark} alt="" width={30} height={30} />
      <span className={short ? 'max-sm:sr-only' : ''}>Nodekeep</span>
    </Link>
  )
}
