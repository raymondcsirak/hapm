import { useState } from "react";
import { api } from "./api";
import { ErrorText, Field, useAction } from "./ui";

export function Account({ username, onLogout }: { username: string; onLogout: () => void }) {
  const [current, setCurrent] = useState("");
  const [next, setNext] = useState("");
  const [done, setDone] = useState(false);
  const change = useAction();
  const logout = useAction();
  return (
    <>
      <div className="title">
        <h1>{username}</h1>
        <button
          disabled={logout.busy}
          onClick={() =>
            logout.run(async () => {
              await api.logout();
              onLogout();
            })
          }
        >
          Log out
        </button>
      </div>
      <ErrorText>{logout.error}</ErrorText>
      <form
        className="narrow"
        onSubmit={(e) => {
          e.preventDefault();
          setDone(false);
          void change.run(async () => {
            await api.changePassword(current, next);
            setCurrent("");
            setNext("");
            setDone(true);
          });
        }}
      >
        <h2>Change password</h2>
        <input type="hidden" autoComplete="username" value={username} />
        <Field label="Current password">
          {(p) => (
            <input {...p} type="password" value={current} onChange={(e) => setCurrent(e.target.value)} required autoComplete="current-password" />
          )}
        </Field>
        <Field label="New password" hint="10 to 72 characters. Other devices are logged out.">
          {(p) => (
            <input
              {...p}
              type="password"
              value={next}
              onChange={(e) => setNext(e.target.value)}
              required
              minLength={10}
              maxLength={72}
              autoComplete="new-password"
            />
          )}
        </Field>
        <ErrorText>{change.error}</ErrorText>
        {done && <p role="status">Password changed.</p>}
        <button className="primary" disabled={change.busy}>
          Change password
        </button>
      </form>
    </>
  );
}
