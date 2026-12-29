import { Link } from '@tanstack/react-router'
import type { Composition } from '../gen/nodekeep/v1/app_pb'
import { Icon } from '../ui/icons'
import { Lines, Load, Note, Section } from '../ui/parts'
import { useComposition } from './use-composition'

export function ComposeCheck({ name, compose }: { name: string; compose: string }) {
  const composition = useComposition(name, compose)
  return <Load from={composition}>{(composition) => composition && <Findings composition={composition} app={name} />}</Load>
}

interface FindingsProps {
  composition: Composition
  /** Whether to say which variables have no value. */
  missing?: boolean
  app?: string
}

export function Findings({ composition, missing: tell = true, app }: FindingsProps) {
  if (composition.error) return <Note title="This file cannot be used">{composition.error}</Note>
  const missing = tell ? composition.variables.filter((variable) => !variable.hasValue) : []
  return (
    <>
      <Section title="Containers">
        <Lines>
          {composition.services.map((service) => (
            <div key={service.name} className="px-4 py-2.5">
              {service.container}
              <span className="text-muted block break-all">{service.image}</span>
            </div>
          ))}
        </Lines>
      </Section>
      {(missing.length > 0 || composition.warnings.length > 0) && (
        <Section title="What to know">
          <Lines>
            {missing.map((variable) => (
              <p key={variable.name} className="flex gap-3 px-4 py-2.5 font-sans">
                <Icon name="key" />
                <span>
                  {variable.name} has no value yet.{' '}
                  <Link to="/secrets/add" search={{ path: app && `apps/${app}`, name: variable.name }} className="link">
                    Add it
                  </Link>
                </span>
              </p>
            ))}
            {composition.warnings.map((warning) => (
              <p key={warning} className="flex gap-3 px-4 py-2.5 font-sans">
                <span className="text-medium">
                  <Icon name="alert" />
                </span>
                {warning}
              </p>
            ))}
          </Lines>
        </Section>
      )}
    </>
  )
}
