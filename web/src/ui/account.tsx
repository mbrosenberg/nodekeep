import { Button } from './action'
import { useNotice } from './notice-context'

const initialsOf = (name: string) =>
  name
    .split(/\s+/)
    .slice(0, 2)
    .map((word) => [...word][0] ?? '')
    .join('')

interface AccountProps {
  name: string
  /** For fingers, instead of a pointer. */
  large?: boolean
  className?: string
}

/** Who is signed in, and the way out. */
export function Account({ name, large, className = '' }: AccountProps) {
  const notice = useNotice()
  const signOut = async () => {
    const response = await fetch('/auth/logout', { method: 'POST' }).catch(() => undefined)
    // The session still works, so nobody may believe that it has ended.
    if (response?.ok) window.location.assign('/sign-in')
    else notice('You are still signed in, because Nodekeep does not answer. Try it again.')
  }
  return (
    <div className={`flex items-center ${className}`}>
      <span aria-hidden="true" className={`bg-ground-3 text-bone-2 flex flex-none items-center justify-center rounded-full font-medium uppercase ${large ? 'type-small mr-3 size-8' : 'mr-2 size-6 text-[10px]'}`}>
        {initialsOf(name)}
      </span>
      <span className={`min-w-0 flex-1 truncate font-medium ${large ? 'type-name' : ''}`}>{name}</span>
      {large ? (
        <Button word="Sign out" kind="outlined" onClick={() => void signOut()} />
      ) : (
        <Button word="Sign out" kind="link" className="type-small! text-bone-3! hover:text-bone-1! ml-2" onClick={() => void signOut()} />
      )}
    </div>
  )
}
