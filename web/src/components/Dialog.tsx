import { Dialog as Radix } from "radix-ui";
import { X } from "lucide-react";
import { useState, type ReactNode } from "react";
import { Button } from "./Button";
import { Form, FormActions, TextField } from "./Form";
import { Notice } from "./Status";
import css from "./Dialog.module.css";

type DialogProps = { title: string; description?: ReactNode; wide?: boolean; onClose: () => void; children: ReactNode };

/** Open for as long as it is rendered. */
export function Dialog({ title, description, wide, onClose, children }: DialogProps) {
  return (
    <Radix.Root open onOpenChange={(open) => !open && onClose()}>
      <Radix.Portal>
        <Radix.Overlay className={css.overlay}>
          <Radix.Content className={`${css.dialog} ${wide ? css.wide : ""}`} {...(description ? {} : { "aria-describedby": undefined })}>
            <header className={css.header}>
              <Radix.Title className={css.title}>{title}</Radix.Title>
              <Radix.Close className={css.close} aria-label="Close"><X size={18} /></Radix.Close>
            </header>
            {description && <Radix.Description className={css.description} asChild><div>{description}</div></Radix.Description>}
            {children}
          </Radix.Content>
        </Radix.Overlay>
      </Radix.Portal>
    </Radix.Root>
  );
}

type ConfirmProps = {
  title: string;
  wide?: boolean;
  description?: ReactNode;
  /** The button, named after what it does. */
  action: string;
  danger?: boolean;
  /** Makes the person type this name first. */
  typeName?: string;
  busy?: boolean;
  disabled?: boolean;
  error?: string | null;
  onConfirm: () => void;
  onClose: () => void;
  children?: ReactNode;
};

export function ConfirmDialog(p: ConfirmProps) {
  const [typed, setTyped] = useState("");
  return (
    <Dialog title={p.title} wide={p.wide} description={p.description} onClose={p.onClose}>
      <Form onSubmit={p.onConfirm}>
        {p.children}
        {p.typeName && <TextField label={`Type ${p.typeName} to confirm`} value={typed} onChange={setTyped} mono />}
        {p.error && <Notice tone="bad">{p.error}</Notice>}
        <FormActions>
          <Button onClick={p.onClose}>Cancel</Button>
          <Button submit kind={p.danger ? "danger" : "primary"} busy={p.busy} disabled={p.disabled || (p.typeName !== undefined && typed !== p.typeName)}>{p.action}</Button>
        </FormActions>
      </Form>
    </Dialog>
  );
}
