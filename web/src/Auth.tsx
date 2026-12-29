import { type FormEvent, type ReactNode, useState } from "react";
import { api } from "./api";
import { Restore } from "./Settings";
import { ErrorText, Field, Logo, useAction } from "./ui";

function Gate({ title, children, after, onSubmit }: { title: string; children: ReactNode; after?: ReactNode; onSubmit: (e: FormEvent) => void }) {
  return (
    <main className="gate">
      <form className="glass" onSubmit={onSubmit}>
        <Logo size={44} />
        <h1>{title}</h1>
        {children}
      </form>
      {after && <div className="glass">{after}</div>}
    </main>
  );
}

export function Setup({ onDone }: { onDone: () => void }) {
  const [token, setToken] = useState("");
  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");
  const { busy, error, run } = useAction();
  return (
    <Gate
      title="Set up HAPM"
      after={
        <details>
          <summary>Restore a backup instead</summary>
          <p>Enter the setup token above, and choose the file.</p>
          <Restore token={token} />
        </details>
      }
      onSubmit={(e) => {
        e.preventDefault();
        void run(async () => {
          await api.setup(token.trim(), username, password);
          onDone();
        });
      }}
    >
      <Field
        label="Setup token"
        hint={
          <>
            It is in the container's log. With Docker Compose: <code>docker compose logs hapm | grep token</code>
          </>
        }
      >
        {(p) => <input {...p} value={token} onChange={(e) => setToken(e.target.value)} required autoFocus autoComplete="off" />}
      </Field>
      <Field label="User name">
        {(p) => <input {...p} value={username} onChange={(e) => setUsername(e.target.value)} required maxLength={100} autoComplete="username" />}
      </Field>
      <Field label="Password" hint="10 to 72 characters">
        {(p) => (
          <input
            {...p}
            type="password"
            value={password}
            onChange={(e) => setPassword(e.target.value)}
            required
            minLength={10}
            maxLength={72}
            autoComplete="new-password"
          />
        )}
      </Field>
      <ErrorText>{error}</ErrorText>
      <button className="primary" disabled={busy}>
        Create user
      </button>
    </Gate>
  );
}

export function Login({ onDone }: { onDone: () => void }) {
  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");
  const { busy, error, run } = useAction();
  return (
    <Gate
      title="Log in to HAPM"
      onSubmit={(e) => {
        e.preventDefault();
        void run(async () => {
          await api.login(username, password);
          onDone();
        });
      }}
    >
      <Field label="User name">
        {(p) => <input {...p} value={username} onChange={(e) => setUsername(e.target.value)} required autoFocus autoComplete="username" />}
      </Field>
      <Field label="Password">
        {(p) => (
          <input
            {...p}
            type="password"
            value={password}
            onChange={(e) => setPassword(e.target.value)}
            required
            autoComplete="current-password"
          />
        )}
      </Field>
      <ErrorText>{error}</ErrorText>
      <button className="primary" disabled={busy}>
        Log in
      </button>
      <details>
        <summary>Forgot your password?</summary>
        <p>
          Run this on the server. It prints a new password: <code>docker compose exec hapm hapm reset-password</code>
        </p>
      </details>
    </Gate>
  );
}
