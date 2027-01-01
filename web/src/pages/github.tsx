import { Code, ConnectError } from '@connectrpc/connect'
import { useState } from 'react'
import { messageOf } from '../api'
import type { ListRepositoriesResponse, Repository } from '../gen/nodekeep/v1/app_pb'
import { Button, ButtonLink } from '../ui/action'
import { useDraft } from '../ui/draft'
import { Choice, Fields, TextField } from '../ui/form'
import { count, when } from '../ui/format'
import { Item, Load, Note, Section } from '../ui/parts'
import { usePropose } from '../ui/propose'
import { keyOfSecret } from './secret-texts'
import { useRepositories } from './use-github'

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
  const secret = { path: 'platform/github', name: kinds[kind].token }
  return <ButtonLink word="Change" label={`Change the ${kinds[kind].field.toLowerCase()}`} to="/secrets/change" search={{ ...secret, open: keyOfSecret(secret) }} />
}

const codeOf = (error: unknown) => ConnectError.from(error).code

/** Says why GitHub does not tell the repositories of the user. */
function Unreadable({ access: { problem, refused }, onRetry }: { access: ListRepositoriesResponse; onRetry: () => unknown }) {
  return (
    <Note title="GitHub cannot be read" action={refused ? <ChangeToken kind="repositories" /> : <Button word="Try again" onClick={() => onRetry()} />}>
      {problem}
    </Note>
  )
}

/** Shows which access to GitHub there is. */
export function GitHubSettings() {
  const repositories = useRepositories()
  return (
    <Load from={repositories}>
      {(access) => (
        <>
          {access.problem && <Unreadable access={access} onRetry={repositories.refetch} />}
          {all.map(
            (kind) =>
              hasToken(access, kind) &&
              // What says that GitHub refuses this token leads to it already.
              !(kind === 'repositories' && access.refused) && (
                <Item key={kind} title={kinds[kind].title} action={<ChangeToken kind={kind} />}>
                  {kind === 'repositories' && !access.problem ? `Connected, with ${count(access.repositories.length, 'repository', 'repositories')}` : 'Connected'}
                </Item>
              ),
          )}
          <Connect needs={all.filter((kind) => !hasToken(access, kind))} />
        </>
      )}
    </Load>
  )
}

/**
 * Says why something cannot be read, and leads to the tokens for what is private on GitHub. The
 * first of needs is the one without which it does not work. Without needs, no token helps.
 */
export function GitHubAccess({ needs, error }: { needs: TokenKind[]; error?: unknown }) {
  const { data: access, refetch } = useRepositories()
  const [first] = needs
  const known = access !== undefined && first !== undefined
  const connected = known && hasToken(access, first)
  const hidden = known && Boolean(error) && codeOf(error) === Code.NotFound
  const refused = Boolean(error) && codeOf(error) === Code.PermissionDenied
  return (
    <>
      {Boolean(error) && (
        <Note title="This cannot be used" action={connected && (hidden || refused) && <ChangeToken kind={first} />}>
          {messageOf(error)}
          {hidden && ` If it is private, ${connected ? 'the token of Nodekeep may not include it' : 'Nodekeep needs a token for it'}.`}
        </Note>
      )}
      {!error && first === 'repositories' && access?.problem && <Unreadable access={access} onRetry={refetch} />}
      <Connect needs={known && !connected ? needs.filter((kind) => !hasToken(access, kind)) : []} open={hidden} />
    </>
  )
}

const nothing: Record<TokenKind, string> = { repositories: '', images: '' }

/**
 * Offers a connection, and asks for the tokens once somebody wants it, or if it is open. GitHub
 * shows a token only once, so one that is typed in stays also while there is no need for it.
 */
function Connect({ needs, open = false }: { needs: TokenKind[]; open?: boolean }) {
  const [asked, setAsked] = useState(false)
  const { draft: tokens, change, savedBy } = useDraft('github', nothing)
  const propose = usePropose(undefined, savedBy)
  if (needs.length === 0) return null
  const values = needs.flatMap((kind) => (tokens[kind].trim() ? [{ name: kinds[kind].token, value: tokens[kind].trim() }] : []))
  if (!asked && !open && values.length === 0) {
    return (
      <Item title={needs.length > 1 ? 'Private repositories and images' : needs.map((kind) => kinds[kind].title)} action={<Button word="Connect GitHub" onClick={() => setAsked(true)} />}>
        Not connected. What is public needs no token.
      </Item>
    )
  }
  const cancel = () => {
    setAsked(false)
    change(nothing)
  }
  const connect = () => {
    // What is typed in keeps the fields open until it is saved.
    setAsked(false)
    propose.mutate({ case: 'setSecrets', value: { path: 'platform/github', values } })
  }
  const isReady = values.length > 0 && !propose.isPending
  return (
    // It is also in the middle of other forms, and the browser knows no form within a form.
    <div
      role="form"
      aria-label="Connect GitHub"
      onKeyDown={(event) => {
        if (event.key !== 'Enter' || !(event.target instanceof HTMLInputElement)) return
        event.preventDefault()
        if (isReady) connect()
      }}
      className="flex flex-col gap-4"
    >
      <Fields>
        {needs.map((kind) => (
          <TextField
            key={kind}
            title={kinds[kind].field}
            secret
            value={tokens[kind]}
            onChange={(token) => change({ [kind]: token })}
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
      <div className="flex gap-2">
        <Button word="Connect GitHub" onClick={connect} disabled={!isReady} />
        {!open && <Button word="Cancel" onClick={cancel} />}
      </div>
    </div>
  )
}

/** Asks for a repository, and offers those of the user. */
export function Repositories({ value, onChange }: { value: string; onChange: (value: string) => void }) {
  const repositories = useRepositories()
  const about = (repository: Repository) => [repository.private ? 'Private' : 'Public', repository.pushTime && `changed ${when(repository.pushTime)}`].filter(Boolean).join(', ')
  return (
    <>
      <Fields>
        <TextField title="Repository" value={value} onChange={onChange} placeholder="example/photos" hint={`Name or address.${repositories.data?.repositories.length ? ' You can also pick one below.' : ''}`} />
      </Fields>
      <Load from={repositories}>
        {({ repositories }) => {
          const found = repositories.filter((repository) => value === repository.name || repository.name.toLowerCase().includes(value.toLowerCase()))
          if (found.length === 0) return null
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
