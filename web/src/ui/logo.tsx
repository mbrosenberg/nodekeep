import logo from '../logo.svg'

/** The name is always next to it. */
export const Logo = ({ size = 24 }: { size?: number }) => <img src={logo} alt="" width={size} height={size} className="flex-none" />

export const Name = ({ className = '' }: { className?: string }) => (
  <span className={`flex items-center gap-1.5 text-[15px] leading-5 font-semibold [font-stretch:112%] ${className}`}>
    <Logo />
    Nodekeep
  </span>
)
