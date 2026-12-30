import { api, Topic, useCall } from '../api'
import { Empty, Load, Page } from '../ui/parts'
import { addressOf } from './routes'

/** The apps that whoever is signed in can open. */
export function StartPage() {
  const apps = useCall(['my-apps'], (signal) => api.listMyApps({}, { signal }), { topics: [Topic.NETWORK, Topic.PEOPLE] })
  return (
    <Page title="Your apps">
      <Load from={apps}>
        {({ apps }) =>
          apps.length === 0 ? (
            <Empty>There is none that you can open yet.</Empty>
          ) : (
            <ul aria-label="Your apps" className="grid gap-3 sm:grid-cols-[repeat(auto-fill,minmax(240px,1fr))]">
              {apps.map(({ title, host }) => (
                <li key={host}>
                  <a href={addressOf(host)} className="card hover:border-muted flex items-center gap-4 px-4 py-3.5">
                    <span aria-hidden="true" className="bg-soft text-primary flex size-10 flex-none items-center justify-center rounded-lg font-sans text-lg font-semibold uppercase">
                      {[...title][0]}
                    </span>
                    <span className="min-w-0">
                      <span className="block truncate font-sans text-[15px] font-semibold">{title}</span>
                      <span className="text-muted block truncate text-xs">{host}</span>
                    </span>
                  </a>
                </li>
              ))}
            </ul>
          )
        }
      </Load>
    </Page>
  )
}
