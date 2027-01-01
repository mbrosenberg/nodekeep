import { Outlet, useSearch } from '@tanstack/react-router'
import { useState } from 'react'
import { type Change } from '../api'
import type { GetPlaybookResponse, Job, NewerPlaybook, Playbook } from '../gen/nodekeep/v1/automation_pb'
import { SubjectKind } from '../gen/nodekeep/v1/change_pb'
import type { HistoryEntry } from '../gen/nodekeep/v1/history_pb'
import { scheduler } from '../runs'
import { Button, ButtonLink, ChangeButton, Filters } from '../ui/action'
import { Icon } from '../ui/icons'
import { CodeView } from '../ui/code-view'
import { useDraft } from '../ui/draft'
import { FactLine } from '../ui/fact-line'
import { count, dayInText, lately, listOf, nameOf, nearDay } from '../ui/format'
import { Halves } from '../ui/halves'
import { RunLink } from '../ui/live'
import { Mark } from '../ui/mark'
import { Menu } from '../ui/menu'
import { type NodeTime, nodeTime } from '../ui/node-time'
import { InPanel } from '../ui/panel-form'
import { Line, Load, Note, Page, Rows, Section } from '../ui/parts'
import { usePropose } from '../ui/propose'
import { useSettled } from '../ui/use-settled'
import { useLeave } from '../ui/way-back'
import type { Kind } from '../ui/words'
import { nameOfPlaybook } from './automation-texts'
import { linesOf, newerLines } from './playbook-lines'
import { PlaybookText } from './playbook-sources'
import { isOfGitHub, savedText, type Text, textOf } from './playbook-text'
import { useValuesFor } from './playbook-values'
import { outcomeOf } from './run-end'
import { RunResults } from './run-results'
import { shownRuns, useHistoryOfPlaybook, useJobs, useReading } from './use-automation'
import { usePlaybook } from './use-playbook'
import { useWorkloads } from './use-workloads'
import { Values } from './values'
import { VariableFields } from './variable-fields'
import { missingIn } from './variable-values'
import { WhatItDoes } from './what-it-does'

const path = [{ title: 'Automation', link: { to: '/automation' } }, { title: 'Playbooks', link: { to: '/automation/playbooks' } }] as const

export function PlaybookPage() {
  const { name = '', version = 0 } = useSearch({ from: '/automation/playbook' })
  // A run of the playbook must not take the text away while someone edits it.
  const stored = usePlaybook(name, version)
  return (
    <>
      <Load from={stored}>{(data) => data.playbook && <PlaybookView key={`${name} ${data.playbook.version}`} data={data} playbook={data.playbook} />}</Load>
      <Outlet />
    </>
  )
}

/** What the page is for now: the next step on the way from a new text to one that runs. */
function stepFor({ changed, older, newer, playbook: { check, firstRunOf } }: { changed: boolean; older: boolean; newer: boolean; playbook: Playbook }) {
  if (changed || older) return 'Save'
  if (newer) return 'Update'
  if (!check) return firstRunOf ? undefined : 'Check'
  return check.inPlace || check.changeCount === 0 ? undefined : 'Run'
}

/** What somebody should know about the newest version, in a line. */
function State({ playbook: { check, origin, firstRunOf }, newer, time }: { playbook: Playbook; newer?: NewerPlaybook; time: NodeTime }) {
  if (newer) {
    return (
      <Line mark="better">
        <span className="text-bone-1 font-medium">Newer in the repository.</span>{' '}
        <span className="text-bone-2">
          {origin?.commitTime && `This copy is of ${nearDay(origin.commitTime)}. `}
          {newer.commitTime && `The file changed ${dayInText(newer.commitTime).replace(/^\d/, (day) => `on ${day}`)}.`}
        </span>
      </Line>
    )
  }
  if (!check && firstRunOf) return <Line mark="none">{`The first run of ${firstRunOf} checks it.`}</Line>
  if (!check) return <Line mark="none">Not checked yet. Check finds out what it would change, and it runs only after that.</Line>
  const checked = check.time ? ` Checked ${time.when(check.time)}.` : ''
  if (check.inPlace || check.changeCount === 0) return <Line mark="good">Everything is in place.{checked}</Line>
  return <Line mark="look">{`${count(check.changeCount, 'task')} would change something.${checked}`}</Line>
}

function PlaybookView({ data: { content, versions, newer }, playbook }: { data: GetPlaybookResponse; playbook: Playbook }) {
  const { version: shown = 0 } = useSearch({ from: '/automation/playbook' })
  const { name, version, source, check, origin } = playbook
  // A text belongs to the version that it was written for.
  const { draft: { text }, change, savedBy } = useDraft(`text of version ${version}`, { text: textOf(playbook, content) })
  const [isEdited, setEdited] = useState(false)
  // Whoever has checked a playbook with other values runs it with the same.
  const [values] = useValuesFor(name, version)
  // Saving makes a new version, also of an older one. This address may stay with the one that it shows.
  const propose = usePropose({ to: { to: '/automation/playbook', search: { name } } }, savedBy)
  const reading = useReading(useSettled(text.content))
  const jobs = useJobs().data
  const apps = useWorkloads().data?.apps ?? []
  const time = nodeTime(jobs?.timeZone ?? '')
  const older = shown !== 0 && shown !== versions[0]?.number
  const changed = text.content !== content
  const isWritten = !older && (!source || isEdited || changed)
  const title = nameOfPlaybook(playbook)
  const step = stepFor({ changed, older, newer: newer !== undefined && newer.problem === '', playbook })
  const kindOf = (word: string): Kind => (word === step ? 'filled' : 'outlined')
  const start = (change: Change) => propose.mutate(change)
  // Without the values that it needs, a check would only say that they are missing.
  const missing = missingIn(playbook.variables, values)
  const startButton = (word: 'Check' | 'Run', change: Change) =>
    missing ? (
      <ButtonLink word={word} label={`${word}: enter ${missing.title} first`} kind={kindOf(word)} to="/automation/playbook/values" search={{ name }} resetScroll={false} />
    ) : (
      <Button word={word} kind={kindOf(word)} busy={propose.isPending} onClick={() => start(change)} />
    )
  const edit = (content: string) => change({ text: { ...text, content } })
  return (
    <Page
      title={title}
      path={[...path]}
      about={{ kind: SubjectKind.PLAYBOOK, name }}
      state={older ? <Line mark="look">This is version {shown}. Save it to use it again.</Line> : changed ? <Line mark="none">This is not saved yet.</Line> : <State playbook={playbook} newer={newer} time={time} />}
      actions={
        <>
          {step === 'Save' ? (
            <>
              {changed && <Button word="Discard" onClick={() => change({ text: textOf(playbook, content) })} />}
              {older && <ButtonLink word="Show" label="Show the newest version" to="/automation/playbook" search={{ name }} />}
              <Button word="Save" disabled={changed && reading.data?.problem !== ''} busy={propose.isPending} onClick={() => start({ case: 'savePlaybook', value: changed ? { name, ...savedText(text) } : { name, version: shown } })} />
            </>
          ) : (
            <>
              {startButton('Check', { case: 'checkPlaybook', value: { name, variables: values } })}
              {check && startButton('Run', { case: 'runPlaybook', value: { name, variables: values } })}
              {newer && newer.problem === '' && <Button word="Update" label={`Update ${title} from GitHub`} kind={kindOf('Update')} busy={propose.isPending} onClick={() => start({ case: 'updatePlaybook', value: { name, commit: newer.commit, secrets: newer.newSecrets } })} />}
            </>
          )}
          <Menu label={title}>
            <ButtonLink word="Add job" label={`Add job: ${title}`} to="/automation/add-job" search={{ playbook: name }} />
            <ChangeButton word="Remove" subject={title} change={{ case: 'removePlaybook', value: { name } }} then={{ leave: { to: '/automation/playbooks' } }} />
          </Menu>
        </>
      }
    >
      {newer && newer.newSecrets.length > 0 && <Note mark="look" title={`The newer file also reads ${listOf(newer.newSecrets)}`}>Update lets it do that.</Note>}
      {newer?.problem && <Note mark="look" title="The newer file cannot run here">{newer.problem}</Note>}
      {!older && origin?.problem && (
        <Note mark="look" title="Nodekeep does not know whether there is something newer" action={<LookNow />}>
          {origin.problem}
        </Note>
      )}
      <PlaybookFacts playbook={playbook} jobs={jobs?.jobs ?? []} time={time} />
      <Halves
        kind="tool"
        side={
          <FileSection
            playbook={playbook}
            content={content}
            text={text}
            newer={older ? undefined : newer}
            isWritten={isWritten}
            onEdit={edit}
            time={time}
            onWrite={() => setEdited(true)}
          />
        }
      >
        <Load from={reading}>{(reading) => <WhatItDoes reading={reading} limited={isOfGitHub(text)} brief={!changed} />}</Load>
        {playbook.variables.length > 0 && !older && (
          <Section title="Values" note={Object.keys(values).length > 0 ? 'For the next check and run' : undefined} actions={<ButtonLink word="Change" label="Change the values" to="/automation/playbook/values" search={{ name }} resetScroll={false} />}>
            <Values variables={playbook.variables} values={values} apps={apps} />
          </Section>
        )}
        {versions.length > 1 && (
          <Section title="Versions">
            <Rows label="Versions">
              {versions.map(({ number, createTime, actor }) => (
                <li key={number} className="flex items-baseline gap-3 py-2">
                  <span className="type-mono text-bone-3 w-4">{number}</span>
                  <span className="text-bone-2 min-w-0 flex-1">{`${createTime ? lately(createTime) : ''} by ${nameOf(actor)}`}</span>
                  {number === version ? <span className="text-bone-3">shown</span> : <ButtonLink word="Show" label={`Show version ${number}`} to="/automation/playbook" search={{ name, version: number }} />}
                </li>
              ))}
            </Rows>
          </Section>
        )}
      </Halves>
      <Results name={name} jobs={jobs?.jobs ?? []} apps={apps} time={time} />
    </Page>
  )
}

/** Looks for a newer file at once. The job does that each hour, for versions of everything. */
const LookNow = () => <ChangeButton word="Look now" subject="for a newer file" change={{ case: 'runJob', value: { name: 'versions' } }} />

function PlaybookFacts({ playbook, jobs, time }: { playbook: Playbook; jobs: Job[]; time: NodeTime }) {
  const { name, source, path, origin, template, lastRun, secrets, computesSecrets } = playbook
  const users = jobs.filter(({ settings }) => settings?.playbook === name)
  const [user] = users
  const outcome = lastRun && outcomeOf(lastRun)
  return (
    <FactLine
      label={`About ${nameOfPlaybook(playbook)}`}
      facts={[
        source
          ? { label: 'Source', value: <span className="font-mono text-[13px]">{source.repository}</span>, more: <span className="font-mono">{`${path}, ${source.ref}`}</span>, href: origin?.url }
          : { label: 'Source', value: template ? 'A template' : 'Written here', more: template || <span className="font-mono">{name}</span> },
        user
          ? { label: 'Used by', value: count(users.length, 'job'), more: users.length === 1 ? user.scheduleText : listOf(users.map(({ settings }) => settings?.title ?? '')), link: users.length === 1 ? { to: '/automation/job', search: { name: user.name } } : { to: '/automation' } }
          : { label: 'Used by', value: 'No job', more: 'It runs when you press Run' },
        {
          label: 'Last run',
          value:
            lastRun?.startTime && outcome ? (
              <RunLink id={lastRun.id} className="target inline-flex items-baseline gap-2 underline-offset-3 hover:underline">
                <Mark kind={outcome.mark} />
                {`${outcome.mark === 'wrong' ? 'Failed ' : ''}${time.when(lastRun.startTime)}`.replace(/^./, (letter) => letter.toUpperCase())}
              </RunLink>
            ) : (
              'Never'
            ),
          more: outcome && (outcome.mark === 'wrong' ? outcome.title.replace(/^Failed a?/, 'A') : outcome.title),
        },
        { label: 'Reads', value: secrets.length > 0 ? count(secrets.length, 'secret') : computesSecrets ? 'Some secret' : 'No secret', more: secrets.length > 0 && <span className="font-mono">{secrets.join(', ')}</span>, link: secrets.length > 0 ? { to: '/secrets' } : undefined },
      ]}
    />
  )
}

interface FileSectionProps {
  playbook: Playbook
  content: string
  text: Text
  newer?: NewerPlaybook
  /** Whether somebody writes it here now. */
  isWritten: boolean
  onEdit: (content: string) => void
  onWrite: () => void
  time: NodeTime
}

/** The text of a playbook: to read for a copy from GitHub, and to write for all others. */
function FileSection({ playbook: { source, path, origin }, content, text, newer, isWritten, onEdit, onWrite, time }: FileSectionProps) {
  const [isNewer, setNewer] = useState(false)
  const shown = isNewer && !isWritten ? newer : undefined
  const lines = shown ? newerLines(shown.lines) : linesOf(content)
  const length = count(linesOf(content).length, 'line')
  const dayOfCopy = origin?.commitTime && nearDay(origin.commitTime)
  return (
    <Section
      title="The file"
      note={source ? 'A copy. Nodekeep gets a newer one when you say so.' : undefined}
      actions={newer && !isWritten ? <Filters label="Which file" filters={[{ title: 'Copy here' }, { title: 'What is newer' }]} chosen={shown ? 1 : 0} onChoose={(index) => setNewer(index === 1)} /> : undefined}
    >
      {isWritten ? (
        <PlaybookText content={text.content} onChange={onEdit} />
      ) : (
        <CodeView
          title={path || 'playbook.yml'}
          note={shown ? `In the repository since ${shown.commitTime ? dayInText(shown.commitTime) : 'a while'}, ${count(shown.changeCount, 'line differs', 'lines differ')}` : dayOfCopy ? `The copy of ${dayOfCopy}, ${length}` : length}
          lines={lines}
          foot={shown && 'Update gets this file. Until then the jobs run the copy.'}
          action={
            <>
              {source && !shown && <Button word="Change" kind="link" label="Change the copy" onClick={onWrite} />}
              {origin?.url && (
                <a href={origin.url} target="_blank" rel="noreferrer" className="link target">
                  Open on GitHub
                  <Icon name="out" size={12} className="text-bone-3 ml-1.5 inline" />
                </a>
              )}
            </>
          }
        />
      )}
      {source && !newer && !isWritten && origin?.lookTime && !origin.problem && (
        <p className="type-small text-bone-3">
          {origin.commit ? 'This is the newest one' : 'Somebody has changed the copy here. The file is the same as then'}, as of {time.when(origin.lookTime)}. <LookNow />
        </p>
      )}
    </Section>
  )
}

const kinds = ['run_playbook', 'check_playbook']

/** How the playbook has ended lately, whoever has started it. */
function Results({ name, jobs, apps, time }: { name: string; jobs: Job[]; apps: { name: string; title: string }[]; time: NodeTime }) {
  const history = useHistoryOfPlaybook(name)
  const startedBy = ({ actor, run }: HistoryEntry) => {
    if (actor !== scheduler) return nameOf(actor)
    const settings = jobs.find((job) => job.name === run?.job)?.settings
    const when = settings?.schedule?.when
    return when?.case === 'newVersionOf' ? `A new version of ${apps.find((app) => app.name === when.value)?.title ?? when.value}` : `Job ${settings?.title ?? run?.job}`
  }
  return (
    <Section title="Results" note={`The last ${shownRuns} runs and checks`}>
      <Load from={history} waiting={<RunResults runs={undefined} time={time} startedBy={startedBy} />}>
        {({ entries }) => <RunResults runs={entries.filter(({ run }) => run && kinds.includes(run.change)).slice(0, shownRuns)} time={time} startedBy={startedBy} />}
      </Load>
    </Section>
  )
}

/** Other values for the next check and run, next to the page of the playbook. */
export function PlaybookValues() {
  const { name = '' } = useSearch({ from: '/automation/playbook/values' })
  const playbook = usePlaybook(name, 0).data?.playbook
  const [values, setValues] = useValuesFor(name, playbook?.version ?? 0)
  const apps = useWorkloads().data?.apps ?? []
  const leave = useLeave({ to: '/automation/playbook', search: { name } })
  if (!playbook) return null
  return (
    <InPanel title="Values" leave={leave} foot={<Button word="Close" className="ml-auto" onClick={leave} />}>
      <p className="text-bone-2">They are for the next check and the next run from this page. A job has its own.</p>
      <VariableFields variables={playbook.variables} values={values} onChange={setValues} apps={apps} />
    </InPanel>
  )
}
