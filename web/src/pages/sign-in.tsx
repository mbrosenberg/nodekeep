import { useSearch } from '@tanstack/react-router'
import { ServerLink } from '../ui/action'
import { Logo } from '../ui/logo'
import { Note } from '../ui/parts'

const problems: Record<string, string> = {
  denied: 'Pocket ID signed you in, but Nodekeep did not accept it.',
  failed: 'The sign-in did not work. Try it again.',
}

export function SignInPage() {
  const { problem, return_to } = useSearch({ from: '/sign-in' })
  return (
    <main className="mx-auto flex min-h-dvh max-w-[392px] flex-col justify-center gap-6 px-4">
      <title>Sign in · Nodekeep</title>
      <Logo size={32} />
      <h1 className="type-title wrap-anywhere">Sign in to {window.location.hostname}</h1>
      {problem && <Note title="Not signed in">{problems[problem] ?? problems.failed}</Note>}
      <ServerLink word="Sign in with passkey" href={`/auth/login?return_to=${encodeURIComponent(return_to ?? '/')}`} className="min-h-10!" />
    </main>
  )
}
