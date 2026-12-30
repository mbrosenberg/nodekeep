import { type LinkProps, useNavigate } from '@tanstack/react-router'
import { type KeyboardEvent, useEffect, useId, useRef, useState } from 'react'
import { useWorkloads } from '../pages/use-workloads'

/** Something to go to. */
export interface Place {
  title: string
  /** What it is, or where in the menu. */
  kind: string
  link: LinkProps
}

const most = 8

/** Finds pages, apps, services, and containers by name. */
export function Search({ pages }: { pages: Place[] }) {
  const [text, setText] = useState('')
  const [open, setOpen] = useState(false)
  const [chosen, setChosen] = useState(0)
  const input = useRef<HTMLInputElement>(null)
  const list = useId()
  const navigate = useNavigate()
  const found = useMatches(pages, text, open)
  const shown = open && text.trim() !== ''

  useEffect(() => {
    const focus = (event: globalThis.KeyboardEvent) => {
      if (event.key.toLowerCase() !== 'k' || !(event.ctrlKey || event.metaKey)) return
      event.preventDefault()
      input.current?.focus()
    }
    window.addEventListener('keydown', focus)
    return () => window.removeEventListener('keydown', focus)
  }, [])

  const go = (place: Place | undefined) => {
    if (!place) return
    setText('')
    setChosen(0)
    input.current?.blur()
    void navigate(place.link)
  }
  const press = (event: KeyboardEvent) => {
    const step = { ArrowDown: 1, ArrowUp: -1 }[event.key]
    if (step && found.length > 0) {
      event.preventDefault()
      setChosen((chosen + step + found.length) % found.length)
    }
    if (event.key === 'Enter') go(found[chosen])
    if (event.key === 'Escape') input.current?.blur()
  }
  return (
    <div className="relative mx-auto w-full max-w-80 flex-1">
      <input
        ref={input}
        type="search"
        role="combobox"
        aria-label="Go to"
        aria-expanded={shown}
        aria-controls={list}
        aria-activedescendant={shown && found[chosen] ? `${list}-${chosen}` : undefined}
        placeholder="Go to…  Ctrl K"
        value={text}
        onFocus={() => setOpen(true)}
        onBlur={() => setOpen(false)}
        onKeyDown={press}
        onChange={(event) => {
          setText(event.target.value)
          setChosen(0)
        }}
        className="border-line bg-log placeholder:text-muted min-h-8 w-full rounded-md border px-3"
      />
      <ul id={list} role="listbox" aria-label="Places" hidden={!shown} className="card bg-raised absolute top-full z-30 mt-1.5 w-full overflow-hidden py-1">
        {found.length === 0 && <li className="text-muted px-3 py-1.5 font-sans">Nothing has this name.</li>}
        {found.map((place, index) => (
          <li
            key={`${place.kind} ${place.title}`}
            id={`${list}-${index}`}
            role="option"
            aria-selected={index === chosen}
            // The input would lose the focus first, and the list would be gone.
            onPointerDown={(event) => event.preventDefault()}
            onPointerMove={() => setChosen(index)}
            onClick={() => go(place)}
            className={`flex cursor-pointer justify-between gap-4 px-3 py-1.5 ${index === chosen ? 'bg-soft' : ''}`}
          >
            <span className="truncate">{place.title}</span>
            <span className="text-muted">{place.kind}</span>
          </li>
        ))}
      </ul>
    </div>
  )
}

/** Returns the places with the text in their name. Names that begin with it are first. */
function useMatches(pages: Place[], text: string, open: boolean): Place[] {
  const workloads = useWorkloads(open).data
  const wanted = text.trim().toLowerCase()
  if (!wanted) return []
  const container = (name: string): Place => ({ title: name, kind: 'Container', link: { to: '/containers/$name', params: { name } } })
  const { apps = [], platform = [], unmanaged = [] } = workloads ?? {}
  const all = [
    ...pages,
    ...apps.map((app): Place => ({ title: app.title, kind: 'App', link: { to: '/apps/$name', params: { name: app.name } } })),
    ...[...platform, ...apps].flatMap((workload) => workload.containers.map(({ name }) => container(name))),
    ...unmanaged.map(({ name }) => container(name)),
  ]
  const place = (title: string) => title.toLowerCase().indexOf(wanted)
  return all
    .filter(({ title }) => place(title) >= 0)
    .sort((a, b) => Number(place(a.title) > 0) - Number(place(b.title) > 0))
    .slice(0, most)
}
