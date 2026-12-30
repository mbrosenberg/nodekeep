import { Icon } from '../ui/icons'

/** What Nodekeep has to say about a Compose file, for a list of lines. */
export const Warnings = ({ warnings }: { warnings: string[] }) =>
  warnings.map((warning) => (
    <p key={warning} className="flex gap-3 px-4 py-2.5 font-sans">
      <span className="text-medium">
        <Icon name="alert" />
      </span>
      {warning}
    </p>
  ))
