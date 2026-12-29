import type { ReactNode } from 'react'
import logoMark from '../../../assets/logo-mark.svg'

/** A centered message that fills the page. */
export function Screen({ title, children }: { title: string; children?: ReactNode }) {
  return (
    <main className="mx-auto flex min-h-dvh max-w-sm flex-col items-center justify-center gap-3 px-6 text-center">
      <img src={logoMark} alt="" width={64} height={64} />
      <h1 className="text-xl font-bold tracking-[-0.02em]">{title}</h1>
      {children}
    </main>
  )
}
