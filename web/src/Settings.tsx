import { type FormEvent, useCallback, useEffect, useRef, useState } from "react";
import { ApiError, api, type Activity, type User } from "./api";
import { Dialog, ErrorText, Field, message, useAction } from "./ui";

const time = new Intl.DateTimeFormat(undefined, { dateStyle: "medium", timeStyle: "short" });

export function Settings({ username, version, onLogout }: { username: string; version: string; onLogout: () => void }) {
  const [users, setUsers] = useState<User[]>([]);
  const [activity, setActivity] = useState<Activity[]>([]);
  const [error, setError] = useState("");
  const logout = useAction();
  const load = useCallback(async () => {
    try {
      const [users, activity] = await Promise.all([api.users(), api.activity()]);
      setUsers(users);
      setActivity(activity);
      setError("");
    } catch (e) {
      setError(message(e));
    }
  }, []);
  useEffect(() => void load(), [load]);
  return (
    <>
      <div className="title top">
        <h1>Settings</h1>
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
      <ErrorText>{logout.error || error}</ErrorText>
      <div className="settings">
      <Users users={users} username={username} reload={load} />
      <Password username={username} reload={load} />
      <Backup username={username} reload={load} />
      <section className="glass block">
        <h2>Restore</h2>
        <p>Replaces everything here with a backup: apps, certificates, users and history. Your sites keep running.</p>
        <Restore />
      </section>
      <section className="glass block">
        <h2>Activity</h2>
        <p>
          Logins and changes to users, Cloudflare accounts and backups. Changes to apps are in the <a href="#history">history</a>.
        </p>
        <ul className="rows">
          {activity.map((a) => (
            <li key={a.id}>
              <div>
                <strong>{a.action}</strong>
                <span className="quiet">
                  {time.format(new Date(a.time))}, {a.username && `${a.username}, `}from {a.address}
                </span>
              </div>
            </li>
          ))}
        </ul>
      </section>
      </div>
      <p className="quiet">HAPM {version}. The licences of HAProxy and the other parts are in the container, in /usr/share/licenses.</p>
    </>
  );
}

function Users({ users, username, reload }: { users: User[]; username: string; reload: () => Promise<void> }) {
  const [adding, setAdding] = useState(false);
  const [removing, setRemoving] = useState<User>();
  const [name, setName] = useState("");
  const [password, setPassword] = useState("");
  return (
    <section className="glass block">
      <div className="title">
        <h2>Users</h2>
        <button
          onClick={() => {
            setName("");
            setPassword("");
            setAdding(true);
          }}
        >
          Add user
        </button>
      </div>
      <p>Every user can change everything.</p>
      <ul className="rows">
        {users.map((user) => (
          <li key={user.id}>
            <strong>{user.username}</strong>
            {user.username === username ? (
              <span className="quiet">This is you</span>
            ) : (
              <button onClick={() => setRemoving(user)} aria-label={`Delete ${user.username}`}>
                Delete
              </button>
            )}
          </li>
        ))}
      </ul>
      {adding && (
        <Dialog
          title="Add user"
          submit="Add user"
          onClose={() => setAdding(false)}
          onSubmit={async () => {
            await api.addUser(name, password);
            await reload();
          }}
        >
          <Field label="User name">
            {(p) => <input {...p} value={name} onChange={(e) => setName(e.target.value)} required maxLength={100} autoComplete="off" />}
          </Field>
          <Field label="Password" hint="10 to 72 characters. They can change it after logging in.">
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
        </Dialog>
      )}
      {removing && (
        <Dialog
          title={`Delete ${removing.username}?`}
          submit="Delete"
          danger
          onClose={() => setRemoving(undefined)}
          onSubmit={async () => {
            await api.deleteUser(removing.id);
            await reload();
          }}
        >
          <p>They are logged out at once.</p>
        </Dialog>
      )}
    </section>
  );
}

function Password({ username, reload }: { username: string; reload: () => Promise<void> }) {
  const [current, setCurrent] = useState("");
  const [next, setNext] = useState("");
  const [done, setDone] = useState(false);
  const { busy, error, run } = useAction();
  return (
    <form
      className="glass block narrow"
      onSubmit={(e) => {
        e.preventDefault();
        setDone(false);
        void run(async () => {
          await api.changePassword(current, next);
          setCurrent("");
          setNext("");
          setDone(true);
          await reload();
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
      <ErrorText>{error}</ErrorText>
      {done && <p role="status">Password changed.</p>}
      <button className="primary" disabled={busy}>
        Change password
      </button>
    </form>
  );
}

function Backup({ username, reload }: { username: string; reload: () => Promise<void> }) {
  const [password, setPassword] = useState("");
  const [backupPassword, setBackupPassword] = useState("");
  const { busy, error, run } = useAction();
  return (
    <form
      className="glass block narrow"
      onSubmit={(e) => {
        e.preventDefault();
        void run(async () => {
          const url = URL.createObjectURL(await api.backup(password, backupPassword));
          const link = document.createElement("a");
          link.href = url;
          link.download = `hapm-${new Date().toISOString().slice(0, 10)}.backup`;
          link.click();
          setTimeout(() => URL.revokeObjectURL(url), 60_000);
          setPassword("");
          setBackupPassword("");
          await reload();
        });
      }}
    >
      <h2>Backup</h2>
      <p>One encrypted file with everything in HAPM, private keys included.</p>
      <input type="hidden" autoComplete="username" value={username} />
      <Field label="Password for the backup" hint="At least 10 characters. Nobody can restore the backup without it, so keep it somewhere else than on this server.">
        {(p) => (
          <input
            {...p}
            type="password"
            value={backupPassword}
            onChange={(e) => setBackupPassword(e.target.value)}
            required
            minLength={10}
            autoComplete="new-password"
          />
        )}
      </Field>
      <Field label="Your own password">
        {(p) => (
          <input {...p} type="password" value={password} onChange={(e) => setPassword(e.target.value)} required autoComplete="current-password" />
        )}
      </Field>
      <ErrorText>{error}</ErrorText>
      <button className="primary" disabled={busy}>
        Download backup
      </button>
    </form>
  );
}

/** The setup page passes its token. */
export function Restore({ token }: { token?: string }) {
  const [file, setFile] = useState<File>();
  const [password, setPassword] = useState("");
  const { busy, error, run } = useAction();
  const form = useRef<HTMLFormElement>(null);
  const submit = (e: FormEvent) => {
    e.preventDefault();
    void run(async () => {
      if (!file) return;
      await api.restore(file, password, token?.trim());
      await restarted();
      if (form.current) location.reload(); // otherwise the login page is there already
    });
  };
  return (
    <form className="narrow" ref={form} onSubmit={submit}>
      <Field label="Backup file">{(p) => <input {...p} type="file" onChange={(e) => setFile(e.target.files?.[0])} required />}</Field>
      <Field label="Password of the backup">
        {(p) => <input {...p} type="password" value={password} onChange={(e) => setPassword(e.target.value)} required autoComplete="off" />}
      </Field>
      <ErrorText>{error}</ErrorText>
      {busy && <p role="status">Checking the backup and restarting HAPM…</p>}
      <button className={token === undefined ? "danger" : "primary"} disabled={busy}>
        {token === undefined ? "Replace everything" : "Restore backup"}
      </button>
    </form>
  );
}

/** Waits for the restored database, which has users but not this session. */
async function restarted() {
  for (let i = 0; i < 60; i++) {
    await new Promise((resolve) => setTimeout(resolve, 1000));
    try {
      if (!(await api.setupNeeded())) await api.me();
    } catch (e) {
      if (e instanceof ApiError && e.status === 401) return;
    }
  }
  throw new Error("HAPM did not come back within a minute. Its log says why.");
}
