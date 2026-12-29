import { ArrowDownNarrowWide, BookOpen, Cloud, Database, Gamepad2, GitBranch, House, Images, Link2, type LucideIcon, MessageCircle, Play, RefreshCw, Shield, Shuffle, UserRound } from "lucide-react";
import { type CSSProperties, type FormEvent, type ReactNode, useEffect, useId, useRef, useState } from "react";
import { flushSync } from "react-dom";
import type { Balance } from "./api";
import { still } from "./engine";

export const message = (error: unknown) => (error instanceof Error ? error.message : String(error));

export const appIcons: Record<string, { title: string; icon: LucideIcon }> = {
  cloud: { title: "Cloud", icon: Cloud },
  image: { title: "Pictures", icon: Images },
  play: { title: "Media", icon: Play },
  git: { title: "Code", icon: GitBranch },
  home: { title: "Home", icon: House },
  game: { title: "Game", icon: Gamepad2 },
  book: { title: "Book", icon: BookOpen },
  chat: { title: "Chat", icon: MessageCircle },
  data: { title: "Database", icon: Database },
  shield: { title: "Shield", icon: Shield },
};
export const balanceIcons: Record<Balance, LucideIcon> = { roundrobin: RefreshCw, leastconn: ArrowDownNarrowWide, random: Shuffle, source: UserRound, uri: Link2 };

export function AppIcon({ name, size = 20 }: { name: string; size?: number }) {
  const Icon = appIcons[name]?.icon ?? Cloud;
  return <Icon size={size} strokeWidth={1.8} aria-hidden />;
}

/** Changes the page and lets the browser morph what both sides share. */
export function morph(update: () => void) {
  if (!document.startViewTransition || still()) return update();
  // The browser skips the animation if, for example, the window changes its size.
  document.startViewTransition(() => flushSync(update)).ready.catch(() => {});
}

/** A damped spring as a CSS easing, so CSS and the map move alike. */
export function springEasing(damping: number, stiffness: number, seconds: number) {
  const w = Math.sqrt(stiffness), z = damping / (2 * w), wd = w * Math.sqrt(1 - z * z);
  const at = (t: number) => 1 - Math.exp(-z * w * t) * (Math.cos(wd * t) + ((z * w) / wd) * Math.sin(wd * t));
  return `linear(${Array.from({ length: 41 }, (_, i) => (i === 40 ? 1 : at((i / 40) * seconds)).toFixed(4)).join(",")})`;
}

export function Light({ state }: { state: "up" | "down" | "unresolved" | "checking" | "idle" | "off" }) {
  return <i className={`light ${state}`} aria-hidden />;
}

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

export function Switch({ label, hint, checked, onChange }: { label: string; hint?: string; checked: boolean; onChange: (checked: boolean) => void }) {
  const id = useId();
  return (
    <div className="field">
      <label className="switch">
        <span>{label}</span>
        <input type="checkbox" role="switch" checked={checked} onChange={(e) => onChange(e.target.checked)} aria-describedby={hint && id} />
      </label>
      {hint && (
        <p className="hint" id={id}>
          {hint}
        </p>
      )}
    </div>
  );
}

/**
 * A setting that saves when you leave it or press Enter. The check returns what
 * is wrong, and so does onSave, if HAProxy refuses it.
 */
export function Text({ label, value, check, onSave, hint, mono, lines, placeholder }: {
  label: string;
  value: string;
  check?: (text: string) => string | undefined;
  onSave: (text: string) => Promise<string | undefined>;
  hint?: ReactNode;
  mono?: boolean;
  lines?: boolean;
  placeholder?: string;
}) {
  const id = useId();
  const [text, setText] = useState(value);
  const [error, setError] = useState<string>();
  const [busy, setBusy] = useState(false);
  useEffect(() => {
    setText(value);
    setError(undefined);
  }, [value]);
  const save = async () => {
    if (busy) return;
    if (text.trim() === value) return setError(undefined);
    const wrong = check?.(text);
    setError(wrong);
    if (wrong) return;
    setBusy(true);
    const refused = await onSave(text.trim());
    setBusy(false);
    // The value is the old one again. Bring back what was typed.
    if (refused) {
      setText(text);
      setError(refused);
    }
  };
  const props = {
    id, value: text, placeholder, className: mono ? "mono" : undefined, spellCheck: false, autoComplete: "off", autoCapitalize: "none", readOnly: busy,
    "aria-invalid": !!error, "aria-describedby": error || hint ? `${id}-h` : undefined, onBlur: save,
  };
  return (
    <div className="field">
      <label htmlFor={id}>{label}</label>
      {lines ? (
        <textarea {...props} rows={Math.max(2, text.split("\n").length)} onChange={(e) => setText(e.target.value)} />
      ) : (
        <input {...props} onChange={(e) => setText(e.target.value)} onKeyDown={(e) => e.key === "Enter" && save()} />
      )}
      {(error || hint) && <p id={`${id}-h`} className={error ? "wrong" : "hint"} role={error ? "alert" : undefined}>{error ?? hint}</p>}
    </div>
  );
}

export function Pick<T extends string>({ label, value, options, disabled, hint, onChange }: {
  label: string; value: T; options: Record<T, string>; disabled?: (v: T) => boolean; hint?: ReactNode; onChange: (v: T) => void;
}) {
  return (
    <Field label={label} hint={hint}>
      {(p) => (
        <select {...p} value={value} onChange={(e) => onChange(e.target.value as T)}>
          {(Object.entries(options) as [T, string][]).map(([v, title]) => <option key={v} value={v} disabled={v !== value && disabled?.(v)}>{title}</option>)}
        </select>
      )}
    </Field>
  );
}

export function Segments<T extends string>({ label, value, options, hint, onChange }: { label: string; value: T; options: Record<T, string>; hint?: string; onChange: (v: T) => void }) {
  const list = Object.entries(options) as [T, string][];
  const name = useId();
  return (
    <fieldset className="field">
      <legend>{label}</legend>
      <div className="segments" style={{ "--n": list.length, "--at": list.findIndex(([v]) => v === value) } as CSSProperties}>
        {list.map(([v, title]) => (
          <label key={v}>
            <input type="radio" name={name} checked={v === value} onChange={() => onChange(v)} />
            {title}
          </label>
        ))}
      </div>
      {hint && <p className="hint">{hint}</p>}
    </fieldset>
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
      className="glass"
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
        <div className="buttons">
          <button type="button" onClick={onClose} disabled={busy}>
            Cancel
          </button>
          <button type="submit" className={danger ? "danger solid" : "primary"} disabled={busy}>
            {busy ? "Working…" : submit}
          </button>
        </div>
      </form>
    </dialog>
  );
}

export function Logo({ size = 30 }: { size?: number }) {
  return (
    <svg className="logo" viewBox="0 0 32 32" width={size} height={size} aria-hidden>
      <path d="M5 16h8M13 16c6 0 5-8 12-8M13 16h12M13 16c6 0 5 8 12 8" />
      <circle cx="26" cy="8" r="2.6" />
      <circle cx="26" cy="16" r="2.6" />
      <circle cx="26" cy="24" r="2.6" />
    </svg>
  );
}
