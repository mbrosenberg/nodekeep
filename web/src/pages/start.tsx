import { api, Topic, useCall } from '../api'
import { Icon } from '../ui/icons'
import { Empty, Load, Page, Rows } from '../ui/parts'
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
            <Rows label="Your apps">
              {apps.map(({ title, host }) => (
                <li key={host}>
                  <a href={addressOf(host)} className="hover:bg-ground-2 -mx-3 flex items-center gap-4 px-3 py-3">
                    <span aria-hidden="true" className="bg-ground-3 text-bone-2 type-name flex size-9 flex-none items-center justify-center rounded-md uppercase">
                      {[...title][0]}
                    </span>
                    <span className="min-w-0 flex-1">
                      <span className="type-name block truncate">{title}</span>
                      <span className="type-mono text-bone-3 block truncate">{host}</span>
                    </span>
                    <Icon name="out" className="text-bone-3" />
                  </a>
                </li>
              ))}
            </Rows>
          )
        }
      </Load>
    </Page>
  )
}
