import { type ReactNode, useId, useMemo, useState } from 'react'
import { Button, type Word } from './action'

const box = 'border-line bg-log text-ink placeholder:text-muted min-h-9 w-full rounded-md border px-3 py-1.5 font-mono text-[13px] max-md:min-h-11 max-md:text-base'

interface FieldProps {
  title: string
  hint?: ReactNode
  children: (props: { id: string; 'aria-describedby': string | undefined; className: string }) => ReactNode
}

/** A name, the control for it, and what helps to fill it in. */
function Field({ title, hint, children }: FieldProps) {
  const id = useId()
  return (
    <div className="flex min-w-0 flex-col gap-1.5">
      <label htmlFor={id} className="font-sans font-medium">
        {title}
      </label>
      {children({ id, 'aria-describedby': hint ? `${id}-hint` : undefined, className: box })}
      {hint && (
        <p id={`${id}-hint`} className="text-muted font-sans">
          {hint}
        </p>
      )}
    </div>
  )
}

interface TextFieldProps {
  title: string
  value: string
  onChange: (value: string) => void
  hint?: ReactNode
  placeholder?: string
  /** Hides the value, and keeps the browser from storing it. */
  secret?: boolean
  required?: boolean
  numeric?: boolean
}

export function TextField({ title, value, onChange, hint, placeholder, secret, required, numeric }: TextFieldProps) {
  return (
    <Field title={title} hint={hint}>
      {(props) => (
        <input
          {...props}
          type={secret ? 'password' : 'text'}
          inputMode={numeric ? 'numeric' : undefined}
          autoComplete={secret ? 'new-password' : 'off'}
          autoCapitalize="off"
          spellCheck={false}
          required={required}
          placeholder={placeholder}
          value={value}
          onChange={(event) => onChange(event.target.value)}
        />
      )}
    </Field>
  )
}

/** Several values, each on a line of its own. */
export function LinesField({ title, value, onChange, hint, placeholder }: Omit<TextFieldProps, 'secret' | 'numeric' | 'required'>) {
  return (
    <Field title={title} hint={hint}>
      {(props) => (
        <textarea
          {...props}
          autoCapitalize="off"
          spellCheck={false}
          placeholder={placeholder}
          rows={Math.max(2, value.split('\n').length)}
          value={value}
          onChange={(event) => onChange(event.target.value)}
        />
      )}
    </Field>
  )
}

export function DateField({ title, value, onChange, min, max }: { title: string; value: string; onChange: (value: string) => void; min: string; max: string }) {
  return <Field title={title}>{(props) => <input {...props} type="date" required min={min} max={max} value={value} onChange={(event) => onChange(event.target.value)} />}</Field>
}

export function TimeField({ title, value, onChange }: { title: string; value: string; onChange: (value: string) => void }) {
  return <Field title={title}>{(props) => <input {...props} type="time" required value={value} onChange={(event) => onChange(event.target.value)} />}</Field>
}

const dayNames = ['Sun', 'Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat']

/** Days of the week, from 0 for Sunday. None stands for all of them. */
export function DaysField({ title, value, onChange }: { title: string; value: number[]; onChange: (value: number[]) => void }) {
  const chosen = value.length === 0 ? [0, 1, 2, 3, 4, 5, 6] : value
  const toggle = (day: number) => {
    const days = chosen.includes(day) ? chosen.filter((other) => other !== day) : [...chosen, day]
    onChange(days.length === 0 ? [day] : days)
  }
  return (
    <fieldset className="card flex flex-wrap gap-x-5 px-4 py-1.5">
      <legend className="sr-only">{title}</legend>
      {[1, 2, 3, 4, 5, 6, 0].map((day) => (
        <label key={day} className="flex min-h-9 cursor-pointer items-center gap-2 max-md:min-h-11">
          <input type="checkbox" checked={chosen.includes(day)} onChange={() => toggle(day)} className="accent-primary size-4" />
          {dayNames[day]}
        </label>
      ))}
    </fieldset>
  )
}

/** Finds something in what the page shows. */
export function SearchField({ title, value, onChange }: { title: string; value: string; onChange: (value: string) => void }) {
  // The value may come back from the address, which takes a moment. The caret would jump.
  const [typed, setTyped] = useState<string>()
  return (
    <input
      type="search"
      aria-label={title}
      placeholder={title}
      value={typed ?? value}
      onFocus={() => setTyped(value)}
      onBlur={() => setTyped(undefined)}
      onChange={(event) => {
        setTyped(event.target.value)
        onChange(event.target.value)
      }}
      className={box}
    />
  )
}

export function SelectField({ title, value, onChange, options }: { title: string; value: string; onChange: (value: string) => void; options: [string, string][] }) {
  return (
    <Field title={title}>
      {(props) => (
        <select {...props} value={value} onChange={(event) => onChange(event.target.value)}>
          {options.map(([value, title]) => (
            <option key={value} value={value}>
              {title}
            </option>
          ))}
        </select>
      )}
    </Field>
  )
}

interface ChoiceFieldProps {
  title: string
  /** What the list shows if nothing is chosen. */
  none: string
  value?: string
  onChange: (value?: string) => void
  /** Groups with a title. Without one, their options come first in the list. */
  groups: [string, [string, string][]][]
}

/** Chooses what a list shows, without a title of its own. */
export function ChoiceField({ title, none, value = '', onChange, groups }: ChoiceFieldProps) {
  const toOption = ([value, title]: [string, string]) => (
    <option key={value} value={value}>
      {title}
    </option>
  )
  return (
    <select aria-label={title} value={value} onChange={(event) => onChange(event.target.value || undefined)} className={`${box} ${value && 'border-primary'}`}>
      <option value="">{none}</option>
      {groups.map(([title, options]) => (title === '' ? options.map(toOption) : options.length > 0 && <optgroup key={title} label={title}>{options.map(toOption)}</optgroup>))}
    </select>
  )
}

export function FileField({ title, hint, file, onChoose }: { title: string; hint?: ReactNode; file: File | undefined; onChoose: (file: File | undefined) => void }) {
  // The field is empty at first, also if somebody comes back to a form with a file.
  const show = (input: HTMLInputElement | null) => {
    if (input && !file) input.value = ''
    if (!input || !file || input.files?.length) return
    const files = new DataTransfer()
    files.items.add(file)
    input.files = files.files
  }
  return (
    <Field title={title} hint={hint}>
      {(props) => <input {...props} ref={show} type="file" onChange={(event) => onChoose(event.target.files?.[0])} />}
    </Field>
  )
}

export interface Option<T extends string> {
  value: T
  title: string
  text?: ReactNode
  note?: ReactNode
}

/** One of several answers, each with its explanation. */
export function Choice<T extends string>({ label, options, value, onChange }: { label: string; options: Option<T>[]; value: T | undefined; onChange: (value: T) => void }) {
  const name = useId()
  return (
    <fieldset className="card [&>label+label]:border-line [&>label+label]:border-t">
      <legend className="sr-only">{label}</legend>
      {options.map((option) => (
        <label key={option.value} className="hover:bg-raised has-checked:bg-raised has-focus-visible:outline-primary flex cursor-pointer items-center gap-3.5 px-4 py-2.5 has-focus-visible:outline-2">
          <input type="radio" name={name} checked={option.value === value} onChange={() => onChange(option.value)} className="accent-primary size-4 flex-none" />
          <span className="min-w-0 flex-1">
            <span className="block break-words">{option.title}</span>
            {option.text && <span className="text-muted block font-sans">{option.text}</span>}
          </span>
          {option.note && <span className="text-muted text-right font-sans">{option.note}</span>}
        </label>
      ))}
    </fieldset>
  )
}

interface CheckBoxProps {
  /** What it chooses, for people who cannot see what is next to it. */
  label: string
  checked: boolean
  /** Tells that it stands for several things, and only some of them are chosen. */
  some?: boolean
  onChange: (checked: boolean) => void
}

/** Chooses something in a list. */
export function CheckBox({ label, checked, some = false, onChange }: CheckBoxProps) {
  return (
    <input
      type="checkbox"
      aria-label={label}
      ref={(box) => {
        if (box) box.indeterminate = some
      }}
      checked={checked}
      onChange={(event) => onChange(event.target.checked)}
      className="accent-primary size-4 flex-none max-md:size-5"
    />
  )
}

/** A number in the middle of a text. */
export function NumberInText({ label, value, onChange }: { label: string; value: string; onChange: (value: string) => void }) {
  return (
    <input
      aria-label={label}
      inputMode="numeric"
      autoComplete="off"
      value={value}
      onChange={(event) => onChange(event.target.value.replace(/\D/g, ''))}
      className="border-line bg-log mx-2 w-16 rounded-md border px-2 py-0.5 text-center max-md:min-h-11 max-md:text-base"
    />
  )
}

export function Toggle({ title, text, checked, onChange }: { title: ReactNode; text?: ReactNode; checked: boolean; onChange: (checked: boolean) => void }) {
  return (
    <label className="flex cursor-pointer items-center gap-3.5 px-4 py-2.5">
      <input type="checkbox" checked={checked} onChange={(event) => onChange(event.target.checked)} className="accent-primary size-4 flex-none" />
      <span className="min-w-0 flex-1">
        <span className="block">{title}</span>
        {text && <span className="text-muted block font-sans">{text}</span>}
      </span>
    </label>
  )
}

/** Fields next to each other, if there is space. */
export function Fields({ children }: { children: ReactNode }) {
  return <div className="card grid gap-x-6 gap-y-4 px-4 py-4 md:grid-cols-[repeat(auto-fit,minmax(220px,1fr))]">{children}</div>
}

/** A text of many lines with their numbers, such as a Compose file. */
export function CodeField({ label, value, onChange }: { label: string; value: string; onChange: (value: string) => void }) {
  const { lines, columns, numbers } = useMemo(() => {
    const all = value.split('\n')
    return { lines: all.length, columns: all.reduce((most, line) => Math.max(most, line.length), 40), numbers: all.map((_, index) => index + 1).join('\n') }
  }, [value])
  return (
    <div className="border-line bg-log focus-within:outline-primary flex overflow-auto rounded-[10px] border text-[12.5px] leading-5 focus-within:outline-2 max-md:text-base max-md:leading-6">
      <pre aria-hidden="true" className="text-muted border-line sticky left-0 flex-none border-r bg-inherit px-3 py-2.5 text-right font-mono select-none">
        {numbers}
      </pre>
      <textarea
        aria-label={label}
        value={value}
        onChange={(event) => onChange(event.target.value)}
        rows={Math.max(lines, 12)}
        cols={columns + 2}
        wrap="off"
        spellCheck={false}
        autoCapitalize="off"
        className="flex-1 resize-none overflow-hidden bg-transparent px-4 py-2.5 font-mono whitespace-pre outline-none"
      />
    </div>
  )
}

interface SaveOrCancelProps {
  cancel: () => void
  disabled?: boolean
  pending: boolean
  /** What the form does, if that is not to save something. */
  word?: Word
}

/** The end of a form. It cannot be sent twice while its change is pending. */
export function SaveOrCancel({ cancel, disabled = false, pending, word = 'Save' }: SaveOrCancelProps) {
  return (
    <div className="flex gap-3">
      <Button word="Cancel" onClick={cancel} />
      <Button word={word} submit disabled={disabled || pending} />
    </div>
  )
}
