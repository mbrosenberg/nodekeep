import { useSearch } from '@tanstack/react-router'
import { ServerLink } from '../ui/action'
import { Note } from '../ui/parts'
import { Logo } from '../ui/shell'

const problems: Record<string, string> = {
  denied: 'Pocket ID signed you in, but Nodekeep did not accept it.',
  failed: 'The sign-in did not work. Try it again.',
}

export function SignInPage() {
  const { problem, return_to } = useSearch({ from: '/sign-in' })
  return (
    <main className="mx-auto flex min-h-dvh max-w-sm flex-col justify-center gap-6 px-4">
      <title>Sign in · Nodekeep</title>
      <div className="flex items-center gap-3">
        <Logo size={32} />
        <h1 className="type-title">Nodekeep</h1>
      </div>
      {problem && <Note title="Not signed in">{problems[problem] ?? problems.failed}</Note>}
      <ServerLink word="Sign in with passkey" href={`/auth/login?return_to=${encodeURIComponent(return_to ?? '/')}`} className="min-h-11" />
    </main>
  )
}
