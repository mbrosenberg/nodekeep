import { Line } from '../ui/parts'

/** What Nodekeep has to say about a Compose file, for a list of lines. */
export const Warnings = ({ warnings }: { warnings: string[] }) =>
  warnings.map((warning) => (
    <Line key={warning} mark="look" className="py-2.5">
      {warning}
    </Line>
  ))
