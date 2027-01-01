import { Dialog as Radix } from "radix-ui";
import { X } from "lucide-react";
import { useState, type ReactNode } from "react";
import { Button } from "./Button";
import { Form, FormActions, TextField } from "./Form";
import { useMissing } from "./Missing";
import { Notice } from "./Status";
import css from "./Dialog.module.css";

type DialogProps = { title: string; description?: ReactNode; wide?: boolean; onClose: () => void; children: ReactNode };

/** What had the focus when a dialog opened. An entry of a menu is gone by the end, so its button stands in. */
function openedFrom(): Element | null {
  const at = document.activeElement;
  const menu = at?.closest("[role=menu]");
  return menu ? document.getElementById(menu.getAttribute("aria-labelledby") ?? "") : at;
}

/** Puts the focus back, or at the start of the page if the button is gone or off by now. */
function giveBack(to: Element | null) {
  if (to instanceof HTMLElement && to.isConnected) to.focus();
  if (document.activeElement === document.body || !document.activeElement) document.getElementById("content")?.focus({ preventScroll: true });
}

/** Open for as long as it is rendered. A click outside does not close it, because what was entered would be lost. */
export function Dialog({ title, description, wide, onClose, children }: DialogProps) {
  const [opener] = useState(openedFrom);
  return (
    <Radix.Root open onOpenChange={(open) => !open && onClose()}>
      <Radix.Portal>
        <Radix.Overlay className={css.overlay}>
          <Radix.Content className={`${css.dialog} ${wide ? css.wide : ""}`} onInteractOutside={(e) => e.preventDefault()} onCloseAutoFocus={(e) => { e.preventDefault(); giveBack(opener); }} {...(description ? {} : { "aria-describedby": undefined })}>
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
  /** What is still needed. The button stays on, and says it once it is pressed. */
  missing?: string | null;
  error?: string | null;
  onConfirm: () => void;
  onClose: () => void;
  children?: ReactNode;
};

export function ConfirmDialog(p: ConfirmProps) {
  const [typed, setTyped] = useState("");
  const { guard, notice } = useMissing(p.missing ?? (p.typeName !== undefined && typed !== p.typeName ? `Type ${p.typeName} exactly as it is written here.` : null));
  return (
    <Dialog title={p.title} wide={p.wide} description={p.description} onClose={p.onClose}>
      <Form onSubmit={guard(p.onConfirm)}>
        {p.children}
        {p.typeName && <TextField label={`Type ${p.typeName} to confirm`} value={typed} onChange={setTyped} mono required />}
        {p.error && <Notice tone="bad">{p.error}</Notice>}
        {notice}
        <FormActions>
          <Button onClick={p.onClose}>Cancel</Button>
          <Button submit kind={p.danger ? "danger" : "primary"} busy={p.busy}>{p.action}</Button>
        </FormActions>
      </Form>
    </Dialog>
  );
}
