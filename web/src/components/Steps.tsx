import { Check, ChevronRight, CircleDashed, LoaderCircle, Minus, X } from "lucide-react";
import type { ReactNode } from "react";
import css from "./Steps.module.css";

export type StepState = "pending" | "running" | "succeeded" | "failed" | "skipped";
const marks = { pending: CircleDashed, running: LoaderCircle, succeeded: Check, failed: X, skipped: Minus };
const words = { pending: "Not started", running: "In progress", succeeded: "Done", failed: "Failed", skipped: "Skipped" };

/** What a job does, one line per step. */
export function StepList({ label, steps }: { label: string; steps: { key: string; label: ReactNode; state: StepState; note?: string | null }[] }) {
  return (
    <ol className={css.steps} aria-label={label}>
      {steps.map((s) => {
        const Mark = marks[s.state];
        return (
          <li key={s.key} className={css[s.state]}>
            <Mark size={16} aria-label={words[s.state]} className={s.state === "running" ? css.turning : undefined} />
            <span>{s.label}{s.note && <span className={css.note}>{s.note}</span>}</span>
          </li>
        );
      })}
    </ol>
  );
}

/** Where the person is in a wizard. */
export function WizardSteps({ steps, current }: { steps: string[]; current: number }) {
  return (
    <ol className={css.wizard} aria-label="Steps">
      {steps.map((s, i) => (
        <li key={s} aria-current={i === current ? "step" : undefined} data-done={i < current || undefined}>
          <span className={css.number}>{i < current ? <Check size={14} aria-label="Done" /> : i + 1}</span>{s}
          {i < steps.length - 1 && <ChevronRight size={15} aria-hidden="true" className={css.next} />}
        </li>
      ))}
    </ol>
  );
}
