/** A sentence in which everything between two backticks is something that a machine wrote, such as an address. */
export function Literals({ small, children }: { small?: boolean; children: string }) {
  return children.split('`').map((part, index) =>
    index % 2 === 1 ? (
      <span key={index} className={`${small ? 'type-mono-small' : 'type-mono'} leading-none! break-words`}>
        {part}
      </span>
    ) : (
      part
    ),
  )
}
