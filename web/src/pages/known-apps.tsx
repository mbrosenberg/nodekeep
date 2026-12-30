import { useState } from 'react'
import { api, useCall } from '../api'
import { Choice, SearchField } from '../ui/form'
import { Empty, Load } from '../ui/parts'

/** Offers the software that Nodekeep knows how to run. */
export function KnownApps({ value, onChange }: { value: string; onChange: (value: string) => void }) {
  const templates = useCall(['app-templates'], (signal) => api.listAppTemplates({}, { signal }))
  const [search, setSearch] = useState('')
  const wanted = search.trim().toLowerCase()
  return (
    <Load from={templates}>
      {({ templates }) => {
        // What is chosen stays visible, because Continue goes on with it.
        const found = templates.filter(({ name, title, text }) => name === value || `${title} ${text}`.toLowerCase().includes(wanted))
        return (
          <>
            <SearchField title="Find an app" value={search} onChange={setSearch} />
            {found.length > 0 ? (
              <Choice label="Known apps" options={found.map(({ name, title, text }) => ({ value: name, title, text }))} value={value} onChange={onChange} />
            ) : (
              <Empty>No known app fits. You can add it from an image or a Compose file.</Empty>
            )}
          </>
        )
      }}
    </Load>
  )
}
