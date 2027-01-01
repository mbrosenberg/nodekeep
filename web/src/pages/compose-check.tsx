import { Link } from '@tanstack/react-router'
import type { App, Composition } from '../gen/nodekeep/v1/app_pb'
import { Line, Load, LongName, Note, Rows, Section } from '../ui/parts'
import { useComposition } from './use-composition'
import { Warnings } from './warnings'

export function ComposeCheck({ app, compose }: { app: App; compose: string }) {
  const composition = useComposition(app.name, compose, app)
  return <Load from={composition}>{(composition) => composition && <Findings composition={composition} app={app.name} />}</Load>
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
        <Rows>
          {composition.services.map((service) => (
            <div key={service.name} className="py-2.5">
              {service.container}
              <LongName className="text-bone-3 block">{service.image}</LongName>
            </div>
          ))}
        </Rows>
      </Section>
      {(missing.length > 0 || composition.warnings.length > 0) && (
        <Section title="What to know">
          <Rows>
            {missing.map((variable) => (
              <Line key={variable.name} mark="look" className="py-2.5">
                {variable.name} has no value yet.{' '}
                {app && variable.signOn ? (
                  <Link to="/apps/$name/network" params={{ name: app }} hash="sign-on" className="link">
                    Turn on the single sign-on
                  </Link>
                ) : (
                  <Link to="/secrets/add" search={{ path: app && `apps/${app}`, name: variable.name }} className="link">
                    Add it
                  </Link>
                )}
              </Line>
            ))}
            <Warnings warnings={composition.warnings} />
          </Rows>
        </Section>
      )}
    </>
  )
}
