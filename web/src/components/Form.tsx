import { Switch } from "radix-ui";
import { useEffect, useId, useState, type FormEvent, type ReactNode } from "react";
import { fileFilter } from "@/lib/device";
import { icons } from "./icons";
import css from "./Form.module.css";

type FieldProps = { label: string; hint?: ReactNode; error?: string | null; optional?: boolean };

function Field({ label, hint, error, optional, children }: FieldProps & { children: (ids: { id: string; describedBy?: string; invalid?: boolean }) => ReactNode }) {
  const id = useId();
  const note = error || hint ? `${id}-note` : undefined;
  // The browser points at the field when the form is sent, as it does for an empty one.
  useEffect(() => {
    const input = document.getElementById(id);
    if (input && "setCustomValidity" in input) (input as HTMLInputElement).setCustomValidity(error || "");
  }, [id, error]);
  return (
    <div className={css.field}>
      <label className={css.label} htmlFor={id}>{label}{optional && <span className={css.optional}> (optional)</span>}</label>
      {children({ id, describedBy: note, invalid: error ? true : undefined })}
      {note && <div id={note} className={error ? css.error : css.hint}>{error || hint}</div>}
    </div>
  );
}

type TextFieldProps = FieldProps & {
  value: string;
  onChange: (value: string) => void;
  required?: boolean;
  disabled?: boolean;
  autoFocus?: boolean;
  placeholder?: string;
  minLength?: number;
  maxLength?: number;
  mono?: boolean;
  /** What the browser may fill in. */
  autoComplete?: string;
};

export function TextField({ type = "text", inputMode, pattern, ...p }: TextFieldProps & { type?: "text" | "password" | "datetime-local" | "search" | "time"; inputMode?: "numeric" | "text"; pattern?: string }) {
  return (
    <Field {...p}>
      {({ id, describedBy, invalid }) => (
        <input id={id} type={type} className={`${css.input} ${p.mono ? css.mono : ""}`} value={p.value} onChange={(e) => p.onChange(e.target.value)}
          required={p.required} disabled={p.disabled} autoFocus={p.autoFocus} placeholder={p.placeholder} minLength={p.minLength} maxLength={p.maxLength}
          inputMode={inputMode} pattern={pattern} autoComplete={p.autoComplete ?? "off"} aria-describedby={describedBy} aria-invalid={invalid} />
      )}
    </Field>
  );
}

type NumberFieldProps = FieldProps & {
  value: number | null;
  onChange: (value: number | null) => void;
  min?: number; max?: number; step?: number; unit?: string; required?: boolean; disabled?: boolean;
};

export function NumberField({ value, onChange, min, max, step, unit, required, disabled, ...field }: NumberFieldProps) {
  return (
    <Field {...field}>
      {({ id, describedBy, invalid }) => (
        <div className={css.unitRow}>
          <input id={id} type="number" className={css.input} value={value ?? ""} min={min} max={max} step={step} required={required} disabled={disabled}
            onChange={(e) => onChange(e.target.value === "" ? null : e.target.valueAsNumber)} aria-describedby={describedBy} aria-invalid={invalid} />
          {unit && <span className={css.unit}>{unit}</span>}
        </div>
      )}
    </Field>
  );
}

export function TextAreaField({ rows = 3, ...p }: TextFieldProps & { rows?: number }) {
  return (
    <Field {...p}>
      {({ id, describedBy, invalid }) => (
        <textarea id={id} rows={rows} className={`${css.input} ${p.mono ? css.mono : ""}`} value={p.value} onChange={(e) => p.onChange(e.target.value)} spellCheck={!p.mono}
          required={p.required} disabled={p.disabled} placeholder={p.placeholder} maxLength={p.maxLength} aria-describedby={describedBy} aria-invalid={invalid} />
      )}
    </Field>
  );
}

export type Option<T extends string> = { value: T; label: string; description?: ReactNode; disabled?: boolean; /** Of SelectField, for options that follow each other. */ group?: string; /** Shown by ChoiceField. */ preview?: ReactNode };

/** Puts options that follow each other into their groups. */
function grouped<T extends string>(options: Option<T>[]) {
  const groups: { name?: string; options: Option<T>[] }[] = [];
  for (const o of options) {
    const last = groups.at(-1);
    if (last && last.name === o.group) last.options.push(o);
    else groups.push({ name: o.group, options: [o] });
  }
  return groups;
}

export function SelectField<T extends string>({ value, onChange, options, placeholder, required, disabled, ...field }: FieldProps & {
  value: T | ""; onChange: (value: T) => void; options: Option<T>[]; placeholder?: string; required?: boolean; disabled?: boolean;
}) {
  return (
    <Field {...field}>
      {({ id, describedBy, invalid }) => (
        <select id={id} className={css.input} value={value} onChange={(e) => onChange(e.target.value as T)} required={required} disabled={disabled} aria-describedby={describedBy} aria-invalid={invalid}>
          {placeholder !== undefined && <option value="" disabled={required}>{placeholder}</option>}
          {grouped(options).map((g) => {
            const list = g.options.map((o) => <option key={o.value} value={o.value} disabled={o.disabled}>{o.label}</option>);
            return g.name ? <optgroup key={g.name} label={g.name}>{list}</optgroup> : list;
          })}
        </select>
      )}
    </Field>
  );
}

/** The main colors of a theme, in the current mode. */
export function ThemePreview({ theme }: { theme: string }) {
  return <span className={css.theme} data-theme={theme} aria-hidden="true"><span /><span /><span /><span /></span>;
}

/** One choice out of a few, each explained. */
export function ChoiceField<T extends string>({ label, value, onChange, options, hint, inline, required }: {
  label: string; value: T | null; onChange: (value: T) => void; options: Option<T>[]; hint?: ReactNode; inline?: boolean; required?: boolean;
}) {
  const name = useId();
  return (
    <fieldset className={css.field}>
      <legend className={css.label}>{label}</legend>
      <div className={inline ? css.choicesInline : css.choices}>
        {options.map((o) => (
          <label key={o.value} className={css.choice} data-disabled={o.disabled || undefined}>
            <input type="radio" name={name} value={o.value} checked={value === o.value} disabled={o.disabled} required={required} onChange={() => onChange(o.value)} />
            <span><span className={css.choiceLabel}>{o.label}</span>{o.description && <span className={css.hint}>{o.description}</span>}</span>
            {o.preview}
          </label>
        ))}
      </div>
      {hint && <div className={css.hint}>{hint}</div>}
    </fieldset>
  );
}

export function CheckboxField({ label, hint, checked, onChange, disabled, required }: {
  label: ReactNode; hint?: ReactNode; checked: boolean; onChange: (checked: boolean) => void; disabled?: boolean; required?: boolean;
}) {
  return (
    <label className={css.check} data-disabled={disabled || undefined}>
      <input type="checkbox" checked={checked} onChange={(e) => onChange(e.target.checked)} disabled={disabled} required={required} />
      <span>{label}{hint && <span className={css.hint}>{hint}</span>}</span>
    </label>
  );
}

export function SwitchField({ label, checked, onChange, disabled, hideLabel }: { label: string; checked: boolean; onChange: (checked: boolean) => void; disabled?: boolean; hideLabel?: boolean }) {
  return (
    <label className={css.switchRow}>
      <Switch.Root className={css.switch} checked={checked} onCheckedChange={onChange} disabled={disabled} aria-label={label}><Switch.Thumb className={css.thumb} /></Switch.Root>
      {!hideLabel && <span>{label}</span>}
    </label>
  );
}

export function FileField({ label, hint, accept, file, onChange, disabled, required }: { label: string; hint?: ReactNode; accept: string; file: File | null; onChange: (file: File | null) => void; disabled?: boolean; required?: boolean }) {
  const Upload = icons.import;
  return (
    <Field label={label} hint={hint}>
      {({ id, describedBy }) => (
        <div className={css.drop} data-disabled={disabled || undefined}>
          <Upload size={20} aria-hidden="true" />
          <span>{file ? file.name : "Drop a file here or choose one"}</span>
          <input id={id} type="file" accept={fileFilter(accept, navigator.userAgent, navigator.maxTouchPoints)} disabled={disabled} required={required && !file} onChange={(e) => onChange(e.target.files?.[0] ?? null)} aria-describedby={describedBy} />
        </div>
      )}
    </Field>
  );
}

/** Groups fields. Submitting never reloads the page. */
export function Form({ onSubmit, children }: { onSubmit: () => void; children: ReactNode }) {
  function submit(e: FormEvent) {
    e.preventDefault();
    e.stopPropagation();
    onSubmit();
  }
  return <form className={css.form} onSubmit={submit}>{children}</form>;
}

/** Search fields that fold behind a button on a narrow screen, so that the content comes first. */
export function Filters({ label = "Search and filter", on, children }: { label?: string; /** Something is filtered now. */ on?: boolean; children: ReactNode }) {
  const [open, setOpen] = useState(false);
  const id = useId();
  const Search = icons.search;
  return (
    <div className={css.filters}>
      <button type="button" className={css.filterButton} aria-expanded={open} aria-controls={id} onClick={() => setOpen(!open)}>
        <Search size={16} aria-hidden="true" />{on ? `${label} (on)` : label}
      </button>
      <div id={id} className={open ? undefined : css.folded}>{children}</div>
    </div>
  );
}

/** Fields side by side where there is room. */
export function FieldRow({ children }: { children: ReactNode }) {
  return <div className={css.fieldRow}>{children}</div>;
}

export function FormActions({ children }: { children: ReactNode }) {
  return <div className={css.actions}>{children}</div>;
}
