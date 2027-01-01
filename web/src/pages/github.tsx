import { Code, ConnectError } from '@connectrpc/connect'
import { Link } from '@tanstack/react-router'
import { useState } from 'react'
import { messageOf } from '../api'
import type { ListRepositoriesResponse, Repository } from '../gen/nodekeep/v1/app_pb'
import { Button, ButtonLink } from '../ui/action'
import { useDraft } from '../ui/draft'
import { Choice, Fields, TextField } from '../ui/form'
import { when } from '../ui/format'
import { LoadInPanel, PanelForm } from '../ui/panel-form'
import { Item, Load, Note, Section } from '../ui/parts'
import { useForm, usePropose } from '../ui/propose'
import { keyOfSecret } from './secret-texts'
import { useGitHubAccount, useRepositories } from './use-github'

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

const nothing: Record<TokenKind, string> = { repositories: '', images: '' }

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

/** The token for a kind, and where to make one. */
function TokenField({ kind, value, onChange, kept }: { kind: TokenKind; value: string; onChange: (value: string) => void; kept?: boolean }) {
  return (
    <TextField
      title={kinds[kind].field}
      secret
      value={value}
      onChange={onChange}
      hint={
        <>
          {kept && 'Leave it empty to keep the one of today. '}
          {kinds[kind].hint}{' '}
          <a href={kinds[kind].createAt} target="_blank" rel="noreferrer" className="link">
            Create it on GitHub
          </a>
        </>
      }
    />
  )
}

const entered = (tokens: Record<TokenKind, string>, of: TokenKind[]) => of.flatMap((kind) => (tokens[kind].trim() ? [{ name: kinds[kind].token, value: tokens[kind].trim() }] : []))

/** Connects Nodekeep with GitHub, or gives it other tokens. */
export function GitHubPanel() {
  const account = useGitHubAccount()
  return (
    <LoadInPanel title="GitHub" next={{ to: '/settings' }} from={account}>
      {(access) => <TokensForm access={access} onRetry={account.refetch} />}
    </LoadInPanel>
  )
}

function TokensForm({ access, onRetry }: { access: ListRepositoriesResponse; onRetry: () => unknown }) {
  const { draft: tokens, change, savedBy, failed } = useDraft('github', nothing)
  const form = useForm({ to: '/settings' }, { savedBy, failed })
  const values = entered(tokens, all)
  const isConnected = access.connected || access.imagesConnected
  return (
    <PanelForm title="GitHub" form={form} disabled={values.length === 0} onSubmit={() => form.propose.mutate({ case: 'setSecrets', value: { path: 'platform/github', values } })}>
      <p className="type-sentence text-bone-2">
        What is public needs no token.{' '}
        {isConnected && (
          <>
            To disconnect GitHub, remove its tokens from the{' '}
            <Link to="/secrets" search={{ text: 'GitHub', of: 'platform' }} className="link">
              secrets
            </Link>
            .
          </>
        )}
      </p>
      {access.problem && (
        <Note title="GitHub cannot be read" action={!access.refused && <Button word="Try again" onClick={() => onRetry()} />}>
          {access.problem}
        </Note>
      )}
      {all.map((kind) => (
        <TokenField key={kind} kind={kind} value={tokens[kind]} onChange={(token) => change({ [kind]: token })} kept={hasToken(access, kind)} />
      ))}
    </PanelForm>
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

/**
 * Offers a connection, and asks for the tokens once somebody wants it, or if it is open. GitHub
 * shows a token only once, so one that is typed in stays also while there is no need for it.
 */
function Connect({ needs, open = false }: { needs: TokenKind[]; open?: boolean }) {
  const [asked, setAsked] = useState(false)
  const { draft: tokens, change, savedBy } = useDraft('github', nothing)
  const propose = usePropose(undefined, savedBy)
  if (needs.length === 0) return null
  const values = entered(tokens, needs)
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
          <TokenField key={kind} kind={kind} value={tokens[kind]} onChange={(token) => change({ [kind]: token })} />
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
