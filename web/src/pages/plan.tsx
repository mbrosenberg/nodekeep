import { useParams, useRouter, useSearch } from '@tanstack/react-router'
import { api, useCall } from '../api'
import { Button, ServerLink } from '../ui/action'
import { Icon } from '../ui/icons'
import { Columns, Difference, Facts, Lines, Load, Note, Page, Section } from '../ui/parts'
import { SeverityMark } from './severity'

const problems: Record<string, string> = {
  denied: 'Nodekeep did not accept the confirmation. Use the passkey of the person who is signed in.',
  busy: 'Another run is changing the same thing. Wait until it has ended, and confirm again.',
  failed: 'The confirmation did not work. Nothing was changed.',
}

export function PlanPage() {
  const { id } = useParams({ from: '/plans/$id' })
  const { problem } = useSearch({ from: '/plans/$id' })
  const router = useRouter()
  // A plan never changes. It only expires.
  const plan = useCall(['plan', id], async (signal) => (await api.getPlan({ planId: id }, { signal })).plan)
  // After an attempt to confirm, the page before this one belongs to Pocket ID.
  const back = () => (problem || !router.history.canGoBack() ? void router.navigate({ to: '/' }) : router.history.back())
  return (
    <Load from={plan}>
      {(plan) => (
        <Page title={plan?.title ?? ''}>
          {problem && <Note title="Not confirmed">{problems[problem] ?? problems.failed}</Note>}
          <Columns
            side={
              <>
                <Section title="What to expect">
                  <Facts facts={[['Offline', plan?.downtime || 'Nothing.'], ['If it fails', plan?.onFailure || 'Nothing else changes.']]} />
                </Section>
                {plan?.warnings.map((warning) => (
                  <p key={warning} className="text-medium flex gap-3 font-sans">
                    <Icon name="alert" size={18} />
                    {warning}
                  </p>
                ))}
                <div className="flex flex-col gap-2.5">
                  <ServerLink word="Confirm with passkey" href={`/auth/confirm?plan=${encodeURIComponent(id)}`} className="min-h-13" />
                  <Button word="Cancel" onClick={back} />
                </div>
                <p className="text-muted font-sans">Your passkey confirms exactly this plan. If anything else is to change, Nodekeep asks again.</p>
              </>
            }
          >
            {plan && plan.differences.length > 0 && (
              <Section title="What changes">
                <Lines>
                  {plan.differences.map((difference) => (
                    <div key={difference.label} className="flex flex-wrap items-center gap-x-4 gap-y-1 px-4 py-2.5">
                      <span className="flex-1 basis-40 font-sans font-semibold">{difference.label}</span>
                      <span className="text-muted flex-[2_1_260px] wrap-anywhere">
                        {difference.before && <span>{difference.before} to </span>}
                        <span className="text-ink">{difference.after || 'nothing'}</span>
                      </span>
                    </div>
                  ))}
                </Lines>
              </Section>
            )}
            {plan && plan.lines.length > 0 && (
              <Section title="Lines that change">
                <Difference lines={plan.lines} />
              </Section>
            )}
            {plan && plan.closes.length > 0 && (
              <Section title="What it closes">
                <ul className="card [&>*+*]:border-line max-h-[60vh] overflow-y-auto! [&>*+*]:border-t">
                  {plan.closes.map((item, index) => (
                    <li key={index} className="flex flex-wrap items-center gap-x-4 gap-y-1 px-4 py-2.5">
                      <span className="w-34 font-semibold">{item.id}</span>
                      <span className="min-w-0 flex-1 basis-52 font-sans">{item.title}</span>
                      <SeverityMark severity={item.severity} />
                    </li>
                  ))}
                </ul>
              </Section>
            )}
            <Section title="What happens">
              <ol className="card [&>*+*]:border-line [&>*+*]:border-t">
                {plan?.steps.map((step, index) => (
                  <li key={index} className="flex gap-4 px-4 py-2.5">
                    <span aria-hidden="true" className="text-muted w-4 text-right">
                      {index + 1}
                    </span>
                    {step}
                  </li>
                ))}
              </ol>
            </Section>
          </Columns>
        </Page>
      )}
    </Load>
  )
}
