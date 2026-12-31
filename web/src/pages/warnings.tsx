import { Mark } from '../ui/mark'

/** What Nodekeep has to say about a Compose file, for a list of lines. */
export const Warnings = ({ warnings }: { warnings: string[] }) =>
  warnings.map((warning) => (
    <p key={warning} className="flex items-baseline gap-2.5 py-2.5">
      <Mark kind="look" />
      {warning}
    </p>
  ))
