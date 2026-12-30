import { Code, ConnectError } from '@connectrpc/connect'
import { useState } from 'react'
import { api, messageOf, Topic, useCall } from '../api'
import type { ListRepositoriesResponse, Repository } from '../gen/nodekeep/v1/app_pb'
import { Button, ButtonLink } from '../ui/action'
import { Choice, Fields, TextField } from '../ui/form'
import { count, when } from '../ui/format'
import { Item, Load, Note, Section } from '../ui/parts'
import { usePropose } from '../ui/propose'

const useRepositories = () => useCall(['repositories'], (signal) => api.listRepositories({}, { signal }), { topics: [Topic.SECRETS] })

/** What a token of GitHub is for. */
export type TokenKind = 'repositories' | 'images'

const all: TokenKind[] = ['repositories', 'images']

const kinds: Record<TokenKind, { title: string; token: string; field: string; hint: string; createAt: string }> = {
  repositories: {
    title: 'Private repositories',
    token: 'TOKEN',
    field: 'Token for private repositories',
    hint: 'Create a fine-grained token that can only read the contents of the repositories you want to run.',
    createAt: 'https://github.com/settings/personal-access-tokens/new',
  },
  images: {
    title: 'Private images',
    token: 'PACKAGES_TOKEN',
    field: 'Token for private images',
    hint: 'Only if your images on ghcr.io are private. GitHub needs a classic token for them, with the scope read:packages alone.',
    createAt: 'https://github.com/settings/tokens/new?scopes=read:packages&description=Nodekeep',
  },
}

const hasToken = ({ connected, imagesConnected }: ListRepositoriesResponse, kind: TokenKind) => (kind === 'repositories' ? connected : imagesConnected)

/** Leads to a token that Nodekeep has already. */
function ChangeToken({ kind }: { kind: TokenKind }) {
  return <ButtonLink word="Change" label={`Change the ${kinds[kind].field.toLowerCase()}`} to="/secrets/edit" search={{ path: 'platform/github', name: kinds[kind].token }} />
}

const isRefused = (error: unknown) => ConnectError.from(error).code === Code.PermissionDenied

const isMissing = (error: unknown) => ConnectError.from(error).code === Code.NotFound

/** Says that a token has ended, and leads to it. */
function Refused({ error }: { error: unknown }) {
  return (
    <Note title="GitHub cannot be read" action={<ChangeToken kind="repositories" />}>
      {messageOf(error)}
    </Note>
  )
}

/** Shows which access to GitHub there is. */
export function GitHubSettings() {
  const repositories = useRepositories()
  if (isRefused(repositories.error)) return <Refused error={repositories.error} />
  return (
    <Load from={repositories}>
      {(access) => {
        if (!access.connected && !access.imagesConnected) return <Connect needs={all} />
        return all.map((kind) =>
          hasToken(access, kind) ? (
            <Item key={kind} title={kinds[kind].title} action={<ChangeToken kind={kind} />}>
              {kind === 'repositories' ? `Connected, with ${count(access.repositories.length, 'repository', 'repositories')}` : 'Connected'}
            </Item>
          ) : (
            <Connect key={kind} needs={[kind]} />
          ),
        )
      }}
    </Load>
  )
}

/**
 * Says why something cannot be read, and leads to the tokens for what is private on GitHub. The
 * first of needs is the one without which it does not work. Without needs, no token helps.
 */
export function GitHubAccess({ needs, error }: { needs: TokenKind[]; error?: unknown }) {
  const { data: access, error: problem } = useRepositories()
  const [first] = needs
  const refused = [error, first === 'repositories' && problem].find(isRefused)
  if (refused) return <Refused error={refused} />
  const hidden = first !== undefined && isMissing(error)
  const missing = access && first && !hasToken(access, first) ? needs.filter((kind) => !hasToken(access, kind)) : []
  return (
    <>
      {Boolean(error) && (
        <Note title="This cannot be used" action={hidden && missing.length === 0 && <ChangeToken kind={first} />}>
          {messageOf(error)}
          {hidden && ` If it is private, ${missing.length > 0 ? 'Nodekeep needs a token for it' : 'the token of Nodekeep may not include it'}.`}
        </Note>
      )}
      {missing.length > 0 && <Connect key={String(hidden)} needs={missing} open={hidden} />}
    </>
  )
}

/** Offers a connection, and asks for the tokens once somebody wants it. */
function Connect({ needs, open = false }: { needs: TokenKind[]; open?: boolean }) {
  const [asked, setAsked] = useState(open)
  const [tokens, setTokens] = useState<Partial<Record<TokenKind, string>>>({})
  const propose = usePropose()
  if (!asked) {
    return (
      <Item title={needs.length > 1 ? 'Private repositories and images' : needs.map((kind) => kinds[kind].title)} action={<Button word="Connect GitHub" onClick={() => setAsked(true)} />}>
        Not connected. What is public needs no token.
      </Item>
    )
  }
  const values = needs.flatMap((kind) => (tokens[kind]?.trim() ? [{ name: kinds[kind].token, value: tokens[kind].trim() }] : []))
  return (
    <form
      aria-label="Connect GitHub"
      onSubmit={(event) => {
        event.preventDefault()
        propose.mutate({ case: 'setSecrets', value: { path: 'platform/github', values } })
      }}
      className="flex flex-col gap-4"
    >
      <Fields>
        {needs.map((kind) => (
          <TextField
            key={kind}
            title={kinds[kind].field}
            secret
            value={tokens[kind] ?? ''}
            onChange={(token) => setTokens({ ...tokens, [kind]: token })}
            hint={
              <>
                {kinds[kind].hint}{' '}
                <a href={kinds[kind].createAt} target="_blank" rel="noreferrer" className="link">
                  Create it on GitHub
                </a>
              </>
            }
          />
        ))}
      </Fields>
      <div className="flex gap-3">
        {!open && <Button word="Cancel" onClick={() => setAsked(false)} />}
        <Button word="Connect GitHub" submit disabled={values.length === 0 || propose.isPending} />
      </div>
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
        <TextField title="Repository" value={value} onChange={onChange} placeholder="example/photos" hint={`Name or address.${repositories.data?.connected ? ' You can also pick one below.' : ''}`} />
      </Fields>
      {/* The access to GitHub says itself if its token has ended. */}
      {!isRefused(repositories.error) && (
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
      )}
    </>
  )
}
