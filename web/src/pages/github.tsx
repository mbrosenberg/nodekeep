import { useState } from 'react'
import { api, Topic, useCall } from '../api'
import type { Repository } from '../gen/nodekeep/v1/app_pb'
import { Button, ButtonLink } from '../ui/action'
import { Choice, Fields, TextField } from '../ui/form'
import { count, when } from '../ui/format'
import { Load, Section } from '../ui/parts'
import { usePropose } from '../ui/propose'

const useRepositories = () => useCall(['repositories'], (signal) => api.listRepositories({}, { signal }), { topics: [Topic.SECRETS] })

/** Asks for access to GitHub, if there is none. Public repositories work without it. */
export function GitHub() {
  return useRepositories().data?.connected === false && <Connect />
}

/** Shows the access to GitHub, or asks for it. */
export function GitHubSettings() {
  return (
    <Load from={useRepositories()}>
      {({ connected, repositories }) =>
        connected ? (
          <div className="card flex flex-wrap items-center gap-x-5 gap-y-3 px-4 py-3">
            <p className="flex-1">Connected, with {count(repositories.length, 'repository', 'repositories')}</p>
            <ButtonLink word="Change" label="Change the token for GitHub" to="/secrets/edit" search={{ path: 'platform/github', name: 'TOKEN' }} />
          </div>
        ) : (
          <Connect />
        )
      }
    </Load>
  )
}

function Connect() {
  const [tokens, setTokens] = useState({ TOKEN: '', PACKAGES_TOKEN: '' })
  const values = Object.entries(tokens).flatMap(([name, value]) => (value.trim() ? [{ name, value: value.trim() }] : []))
  const propose = usePropose()
  return (
    <form
      onSubmit={(event) => {
        event.preventDefault()
        propose.mutate({ case: 'setSecrets', value: { path: 'platform/github', values } })
      }}
      className="flex flex-col gap-4"
    >
      <Fields>
        <TextField
          title="Token for private repositories"
          secret
          value={tokens.TOKEN}
          onChange={(TOKEN) => setTokens({ ...tokens, TOKEN })}
          hint={
            <>
              Create a fine-grained token that can only read the contents of the repositories you want to run.{' '}
              <a href="https://github.com/settings/personal-access-tokens/new" target="_blank" rel="noreferrer" className="link">
                Create it on GitHub
              </a>
            </>
          }
        />
        <TextField
          title="Token for private images"
          secret
          value={tokens.PACKAGES_TOKEN}
          onChange={(PACKAGES_TOKEN) => setTokens({ ...tokens, PACKAGES_TOKEN })}
          hint={
            <>
              Only if your images on ghcr.io are private. GitHub needs a classic token for them, with the scope read:packages alone.{' '}
              <a href="https://github.com/settings/tokens/new?scopes=read:packages&description=Nodekeep" target="_blank" rel="noreferrer" className="link">
                Create it on GitHub
              </a>
            </>
          }
        />
      </Fields>
      <Button word="Connect GitHub" submit className="self-start" disabled={!tokens.TOKEN || propose.isPending} />
    </form>
  )
}

/** Asks for a repository, and offers those of the user. */
export function Repositories({ value, onChange }: { value: string; onChange: (value: string) => void }) {
  const repositories = useRepositories()
  const about = (repository: Repository) => [repository.private ? 'Private' : 'Public', repository.pushTime && `changed ${when(repository.pushTime)}`].filter(Boolean).join(', ')
  return (
    <>
      <Fields>
        <TextField title="Repository" value={value} onChange={onChange} placeholder="example/photos" hint="Name or address. You can also pick one below." />
      </Fields>
      <Load from={repositories}>
        {({ connected, repositories }) => {
          const found = repositories.filter((repository) => value === repository.name || repository.name.toLowerCase().includes(value.toLowerCase()))
          if (!connected || found.length === 0) return null
          return (
            <Section title="Your repositories">
              <Choice
                label="Your repositories"
                options={found.map((repository) => ({ value: repository.name, title: repository.name, text: repository.description, note: about(repository) }))}
                value={value}
                onChange={onChange}
              />
            </Section>
          )
        }}
      </Load>
    </>
  )
}
