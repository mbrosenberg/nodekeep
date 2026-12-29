import { useParams, useRouter, useSearch } from '@tanstack/react-router'
import { api, useCall } from '../api'
import { Button, ServerLink } from '../ui/action'
import { Icon } from '../ui/icons'
import { Facts, Lines, Load, Note, Page, Section } from '../ui/parts'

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
          <div className="flex flex-wrap items-start gap-8">
            <div className="flex min-w-0 flex-[7_1_460px] flex-col gap-7 max-md:basis-full">
              {plan && plan.differences.length > 0 && (
                <Section title="What changes">
                  <Lines>
                    {plan.differences.map((difference) => (
                      <div key={difference.label} className="flex flex-wrap items-center gap-x-4 gap-y-1 px-4 py-2.5">
                        <span className="flex-1 basis-40 font-sans font-semibold">{difference.label}</span>
                        <span className="text-muted flex-[2_1_260px] break-all">
                          {difference.before && <span>{difference.before} to </span>}
                          <span className="text-ink">{difference.after || 'nothing'}</span>
                        </span>
                      </div>
                    ))}
                  </Lines>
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
            </div>
            <div className="flex min-w-0 flex-[4_1_300px] flex-col gap-7 max-md:basis-full">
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
            </div>
          </div>
        </Page>
      )}
    </Load>
  )
}
