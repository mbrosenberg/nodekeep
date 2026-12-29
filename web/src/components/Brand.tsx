import logoMark from '../../../assets/logo-mark.svg'
import { Link } from './Link'

export function Brand() {
  return (
    <Link href="/" className="flex shrink-0 items-center gap-2.5 rounded-lg text-base font-bold tracking-[-0.015em]">
      <img src={logoMark} alt="" width={30} height={30} />
      Nodekeep
    </Link>
  )
}
