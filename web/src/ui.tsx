import { type FormEvent, type ReactNode, useEffect, useId, useRef, useState } from "react";

export const message = (error: unknown) => (error instanceof Error ? error.message : String(error));

/** Runs an action, and keeps its error and whether it is still running. */
export function useAction() {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const run = async (action: () => Promise<unknown>) => {
    setBusy(true);
    setError("");
    try {
      await action();
    } catch (e) {
      setError(message(e));
    } finally {
      setBusy(false);
    }
  };
  return { busy, error, run };
}

export function ErrorText({ children }: { children: string }) {
  return children ? (
    <p className="error" role="alert">
      {children}
    </p>
  ) : null;
}

export function Field({
  label,
  hint,
  children,
}: {
  label: string;
  hint?: ReactNode | false;
  children: (props: { id: string; "aria-describedby"?: string }) => ReactNode;
}) {
  const id = useId();
  return (
    <div className="field">
      <label htmlFor={id}>{label}</label>
      {children(hint ? { id, "aria-describedby": `${id}-hint` } : { id })}
      {hint && (
        <p className="hint" id={`${id}-hint`}>
          {hint}
        </p>
      )}
    </div>
  );
}

export function Check({ label, hint, checked, onChange }: { label: string; hint?: string; checked: boolean; onChange: (checked: boolean) => void }) {
  const id = useId();
  return (
    <div className="check">
      <label>
        <input type="checkbox" checked={checked} onChange={(e) => onChange(e.target.checked)} aria-describedby={hint && id} />
        {label}
      </label>
      {hint && (
        <p className="hint" id={id}>
          {hint}
        </p>
      )}
    </div>
  );
}

/** A switch that saves at once. */
export function Toggle({ label, checked, onChange }: { label: string; checked: boolean; onChange: (checked: boolean) => Promise<unknown> }) {
  const { busy, error, run } = useAction();
  return (
    <label className="toggle" title={error || undefined}>
      <input type="checkbox" role="switch" aria-label={label} checked={checked} disabled={busy} onChange={() => void run(() => onChange(!checked))} />
      {error ? <span role="alert">Failed: {error}</span> : checked ? "On" : "Off"}
    </label>
  );
}

/** A modal form. It closes itself once onSubmit succeeds. */
export function Dialog({
  title,
  submit,
  danger,
  onSubmit,
  onClose,
  children,
}: {
  title: string;
  submit: string;
  danger?: boolean;
  onSubmit: () => Promise<unknown>;
  onClose: () => void;
  children: ReactNode;
}) {
  const ref = useRef<HTMLDialogElement>(null);
  const titleId = useId();
  const { busy, error, run } = useAction();
  useEffect(() => {
    const dialog = ref.current!;
    dialog.showModal();
    return () => dialog.close();
  }, []);
  const send = (event: FormEvent) => {
    event.preventDefault();
    void run(async () => {
      await onSubmit();
      onClose();
    });
  };
  return (
    <dialog
      ref={ref}
      aria-labelledby={titleId}
      onCancel={(event) => {
        event.preventDefault();
        if (!busy) onClose();
      }}
    >
      <form onSubmit={send}>
        <h2 id={titleId}>{title}</h2>
        {children}
        <ErrorText>{error}</ErrorText>
        <div className="actions">
          <button type="button" onClick={onClose} disabled={busy}>
            Cancel
          </button>
          <button type="submit" className={danger ? "danger" : "primary"} disabled={busy}>
            {busy ? "Applying…" : submit}
          </button>
        </div>
      </form>
    </dialog>
  );
}

export function Logo() {
  return <img src="/favicon.svg" alt="" width="28" height="28" />;
}
