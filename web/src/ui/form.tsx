import { type ReactNode, useId, useMemo, useState } from 'react'
import { Button } from './action'
import { Icon } from './icons'
import type { Word } from './words'

// A phone would zoom in on a field with smaller text.
const box = 'border-edge bg-ground-0 placeholder:text-bone-3 min-h-9 w-full rounded-md border px-2.5 py-1.5 max-md:min-h-11 max-md:text-[16px]'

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
      <label htmlFor={id} className="type-small text-bone-2 font-semibold">
        {title}
      </label>
      {children({ id, 'aria-describedby': hint ? `${id}-hint` : undefined, className: box })}
      {hint && (
        <p id={`${id}-hint`} className="type-small text-bone-3">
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
  /** Shows it as what a machine reads, such as an IP address. */
  mono?: boolean
  /** Whether somebody can type at once, for a field that comes after a click. */
  autoFocus?: boolean
  /** What the browser offers while somebody types. Every other value is possible too. */
  suggestions?: string[]
}

export function TextField({ title, value, onChange, hint, placeholder, secret, required, numeric, mono, autoFocus, suggestions }: TextFieldProps) {
  const list = useId()
  return (
    <Field title={title} hint={hint}>
      {(props) => (
        <>
          <input
            {...props}
            list={suggestions && list}
            className={`${props.className} ${mono ? 'font-mono md:text-[13px]' : ''}`}
            type={secret ? 'password' : 'text'}
            inputMode={numeric ? 'numeric' : undefined}
            autoComplete={secret ? 'new-password' : 'off'}
            autoCapitalize="off"
            spellCheck={false}
            required={required}
            autoFocus={autoFocus}
            placeholder={placeholder}
            value={value}
            onChange={(event) => onChange(event.target.value)}
          />
          {suggestions && (
            <datalist id={list}>
              {suggestions.map((value) => (
                <option key={value} value={value} />
              ))}
            </datalist>
          )}
        </>
      )}
    </Field>
  )
}

/** Several values, each on a line of its own. */
export function LinesField({ title, value, onChange, hint, placeholder, required }: Omit<TextFieldProps, 'secret' | 'numeric' | 'mono' | 'autoFocus' | 'suggestions'>) {
  return (
    <Field title={title} hint={hint}>
      {(props) => (
        <textarea
          {...props}
          autoCapitalize="off"
          spellCheck={false}
          required={required}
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

/** Days of the week, from 0 for Sunday. None stands for all of them, so the last one that is chosen stays. */
export function DaysField({ title, value, onChange }: { title: string; value: number[]; onChange: (value: number[]) => void }) {
  const chosen = value.length === 0 ? [0, 1, 2, 3, 4, 5, 6] : value
  const toggle = (day: number) => onChange(chosen.includes(day) ? chosen.filter((other) => other !== day) : [...chosen, day])
  return (
    <fieldset data-rows className="flex flex-wrap gap-x-5 py-1.5">
      <legend className="sr-only">{title}</legend>
      {[1, 2, 3, 4, 5, 6, 0].map((day) => (
        <label key={day} className="flex min-h-9 cursor-pointer items-center gap-2 max-md:min-h-11">
          <input type="checkbox" checked={chosen.includes(day)} disabled={chosen.length === 1 && chosen[0] === day} onChange={() => toggle(day)} />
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
    <span data-search className="relative block min-w-0 flex-none max-sm:w-full">
      <Icon name="search" size={16} className="text-bone-3 pointer-events-none absolute top-1/2 left-2.5 -translate-y-1/2" />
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
        className={`${box} pl-9`}
      />
    </span>
  )
}

interface SelectFieldProps {
  title: string
  value: string
  onChange: (value: string) => void
  /** Each with its value and what it is called. */
  options: [string, string][]
  hint?: ReactNode
  /** Whether the one without a value is no answer. */
  required?: boolean
}

export function SelectField({ title, value, onChange, options, hint, required }: SelectFieldProps) {
  return (
    <Field title={title} hint={hint}>
      {(props) => (
        <select {...props} required={required} className={`${props.className} pr-8`} value={value} onChange={(event) => onChange(event.target.value)}>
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
    <select aria-label={title} value={value} onChange={(event) => onChange(event.target.value || undefined)} className={`${box} pr-8 ${value && 'border-bone-1'}`}>
      <option value="">{none}</option>
      {groups.map(([title, options]) => (title === '' ? options.map(toOption) : options.length > 0 && <optgroup key={title} label={title}>{options.map(toOption)}</optgroup>))}
    </select>
  )
}

export interface Option<T extends string> {
  value: T
  title: string
  text?: ReactNode
  note?: ReactNode
  /** Nobody can choose it now. The text says why. */
  disabled?: boolean
  /** What else there is to say once it is chosen, below it. */
  more?: ReactNode
}

/** One of several answers, each with its explanation. */
export function Choice<T extends string>({ label, titled, options, value, onChange }: { label: string; /** Whether the label is above them, as that of a field. */ titled?: boolean; options: Option<T>[]; value: T | undefined; onChange: (value: T) => void }) {
  const name = useId()
  return (
    <fieldset data-rows className="[&>div+div]:border-rule-1 [&>div+div]:border-t">
      <legend className={titled ? 'type-small text-bone-2 font-semibold' : 'sr-only'}>{label}</legend>
      {options.map((option) => (
        <div key={option.value}>
          <label className="has-disabled:text-bone-3 flex min-h-11 cursor-pointer items-start gap-2.5 py-2.5 [&>input]:mt-0.5 has-disabled:cursor-not-allowed">
            <input type="radio" name={name} disabled={option.disabled} checked={option.value === value} onChange={() => onChange(option.value)} />
            <span className="min-w-0 flex-1">
              <span className="block font-medium break-words">{option.title}</span>
              {option.text && <span className="second-line">{option.text}</span>}
            </span>
            {option.note && <span className="type-small text-bone-3 text-right">{option.note}</span>}
          </label>
          {option.more && option.value === value && <div className="flex flex-col gap-5 pt-1.5 pb-6 pl-[26px] max-md:pl-0">{option.more}</div>}
        </div>
      ))}
    </fieldset>
  )
}

interface PickFieldProps {
  title: string
  /** One line each: what it is, and at the right a few words about it. */
  options: { value: string; note?: ReactNode; disabled?: boolean }[]
  value: string
  onChange: (value: string) => void
  hint?: ReactNode
}

/** One of several things that a machine reads, such as the files of a repository. */
export function PickField({ title, options, value, onChange, hint }: PickFieldProps) {
  const name = useId()
  return (
    <fieldset className="min-w-0">
      <legend className="type-small text-bone-2 mb-1.5 font-semibold">{title}</legend>
      <div className="border-edge bg-ground-0 divide-rule-1 max-h-[370px] divide-y overflow-y-auto rounded-md border">
        {options.map((option) => (
          <label key={option.value} className="has-checked:bg-ground-3 has-disabled:text-bone-3 flex min-h-9 cursor-pointer flex-wrap items-center gap-x-3 px-3 py-1.5 has-disabled:cursor-not-allowed max-md:min-h-11">
            <input type="radio" name={name} required disabled={option.disabled} checked={option.value === value} onChange={() => onChange(option.value)} />
            <span className="type-mono min-w-0 flex-1 basis-40 break-all">{option.value}</span>
            {option.note && <span className="type-small text-bone-3 max-md:basis-full max-md:pl-7 max-md:pb-1">{option.note}</span>}
          </label>
        ))}
      </div>
      {hint && <p className="type-small text-bone-3 mt-1.5">{hint}</p>}
    </fieldset>
  )
}

interface CheckBoxProps {
  /** What it chooses, for people who cannot see what is next to it. */
  label: string
  checked: boolean
  /** Tells that it stands for several things, and only some of them are chosen. */
  some?: boolean
  /** Tells that it chooses the row of a table around it. */
  choice?: boolean
  className?: string
  onChange: (checked: boolean) => void
  /** What is next to it, for a list that says so. */
  children?: ReactNode
}

/** Chooses something in a list. */
export function CheckBox({ label, checked, some = false, choice, className = '', onChange, children }: CheckBoxProps) {
  return (
    <label className={`target flex cursor-pointer items-center gap-3 ${className}`}>
      <input
      type="checkbox"
      aria-label={label}
      ref={(box) => {
        if (box) box.indeterminate = some
      }}
      data-choice={choice}
      checked={checked}
      onChange={(event) => onChange(event.target.checked)}
        className="relative z-1 max-md:size-5"
      />
      {children}
    </label>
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
      className="border-edge bg-ground-0 mx-2 w-16 rounded-md border px-2 py-0.5 text-center max-md:min-h-11 max-md:text-[16px]"
    />
  )
}

export function Toggle({ title, text, checked, onChange }: { title: ReactNode; text?: ReactNode; checked: boolean; onChange: (checked: boolean) => void }) {
  return (
    <label data-rows className="flex cursor-pointer items-start gap-2.5 py-2.5 [&>input]:mt-0.5">
      <input type="checkbox" checked={checked} onChange={(event) => onChange(event.target.checked)} />
      <span className="min-w-0 flex-1">
        <span className="block">{title}</span>
        {text && <span className="second-line">{text}</span>}
      </span>
    </label>
  )
}

interface ChoiceOfManyProps {
  /** What they are, for people who cannot see what is around them. */
  title: string
  options: { value: string; title: string; text?: string }[]
  chosen: string[]
  onChange: (chosen: string[]) => void
}

/** Any number of some options. */
export function ChoiceOfMany({ title, options, chosen, onChange }: ChoiceOfManyProps) {
  return (
    <fieldset data-rows className="[&>label+label]:border-rule-1 [&>label+label]:border-t">
      <legend className="sr-only">{title}</legend>
      {options.map(({ value, title, text }) => (
        <Toggle
          key={value}
          title={title}
          text={text}
          checked={chosen.includes(value)}
          onChange={(checked) => onChange(options.map((option) => option.value).filter((other) => (other === value ? checked : chosen.includes(other))))}
        />
      ))}
    </fieldset>
  )
}

/** Fields next to each other, if there is space. */
export function Fields({ children }: { children: ReactNode }) {
  return <div className="grid gap-x-6 gap-y-5 md:grid-cols-[repeat(auto-fit,minmax(220px,1fr))]">{children}</div>
}

/** A text of many lines with their numbers, such as a Compose file. */
export function CodeField({ label, value, onChange }: { label: string; value: string; onChange: (value: string) => void }) {
  const { lines, columns, numbers } = useMemo(() => {
    const all = value.split('\n')
    return { lines: all.length, columns: all.reduce((most, line) => Math.max(most, line.length), 40), numbers: all.map((_, index) => index + 1).join('\n') }
  }, [value])
  return (
    <div className="plate type-mono focus-within:outline-ice flex overflow-auto focus-within:outline-2 max-md:text-[16px] max-md:leading-6">
      <pre aria-hidden="true" className="text-bone-3 sticky left-0 flex-none bg-inherit px-3 py-2.5 text-right font-mono select-none">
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
    <div className="flex gap-2">
      <Button word={word} submit kind="filled" disabled={disabled} busy={pending} />
      <Button word="Cancel" onClick={cancel} />
    </div>
  )
}
