import { useState } from "react";
import type { Data } from "./App";
import { api, type AccessList } from "./api";
import { Check, Dialog, Field } from "./ui";

export function Access({ accessLists, hosts, services, reload }: Data) {
  const [editing, setEditing] = useState<AccessList | "new">();
  const [deleting, setDeleting] = useState<AccessList>();
  return (
    <>
      <div className="title">
        <h1>Access lists</h1>
        <button className="primary" onClick={() => setEditing("new")}>
          Add access list
        </button>
      </div>
      {accessLists.length === 0 && (
        <p className="empty">
          An access list limits who can open a host or use a TCP service: by address, such as only your own network, or with a password.
        </p>
      )}
      <ul className="routes two">
        {accessLists.map((list) => {
          const users = [
            ...hosts.filter((h) => h.access_list_id === list.id).map((h) => h.domains[0]),
            ...services.filter((s) => s.access_list_id === list.id).map((s) => s.name),
          ];
          return (
            <li key={list.id}>
              <div className="from">
                <strong>{list.name}</strong>
                <span>{describe(list)}</span>
                <span className="quiet">{users.length ? `Used by ${users.join(", ")}` : "Not used yet"}</span>
              </div>
              <div className="row-actions">
                <button onClick={() => setEditing(list)} aria-label={`Edit ${list.name}`}>
                  Edit
                </button>
                <button
                  onClick={() => setDeleting(list)}
                  aria-label={`Delete ${list.name}`}
                  disabled={users.length > 0}
                  title={users.length ? "Something still uses this list" : undefined}
                >
                  Delete
                </button>
              </div>
            </li>
          );
        })}
      </ul>
      {editing && <AccessDialog list={editing === "new" ? undefined : editing} onClose={() => setEditing(undefined)} reload={reload} />}
      {deleting && (
        <Dialog
          title={`Delete ${deleting.name}?`}
          submit="Delete"
          danger
          onClose={() => setDeleting(undefined)}
          onSubmit={async () => {
            await api.deleteAccessList(deleting.id);
            await reload();
          }}
        >
          <p>The history cannot bring it back.</p>
        </Dialog>
      )}
    </>
  );
}

/** What a list does, in one sentence. */
function describe({ rules, users, skip_password }: Pick<AccessList, "rules" | "users" | "skip_password">) {
  const names = (action: string) => rules.filter((r) => r.action === action && r.source).map((r) => r.source);
  const [allowed, denied] = [names("allow"), names("deny")];
  const who = users.length && `a password (${users.map((u) => u.name || "?").join(", ")})`;
  const parts = [];
  if (allowed.length && who) {
    parts.push(skip_password ? `Lets in ${allowed.join(", ")}, and everyone else with ${who}` : `Lets in ${allowed.join(", ")}, with ${who}`);
  } else if (allowed.length) parts.push(`Lets in only ${allowed.join(", ")}`);
  else if (who) parts.push(`Asks everyone for ${who}`);
  if (denied.length) parts.push(`Refuses ${denied.join(", ")}`);
  return `${parts.join(". ")}.`;
}

let lastKey = 0;
type Row<T> = T & { key: number };

function AccessDialog({ list, onClose, reload }: { list?: AccessList; onClose: () => void; reload: Data["reload"] }) {
  const [name, setName] = useState(list?.name ?? "");
  const [rules, setRules] = useState<Row<AccessList["rules"][number]>[]>(() => (list?.rules ?? []).map((r) => ({ ...r, key: ++lastKey })));
  const [users, setUsers] = useState<Row<{ name: string; password: string; old: boolean }>[]>(() =>
    (list?.users ?? []).map((u) => ({ name: u.name, password: "", old: true, key: ++lastKey })),
  );
  const [skip, setSkip] = useState(list?.skip_password ?? false);
  const canSkip = users.length > 0 && rules.some((r) => r.action === "allow");
  const change = <T,>(rows: Row<T>[], key: number, part: Partial<T>) => rows.map((r) => (r.key === key ? { ...r, ...part } : r));
  const result = { rules, users, skip_password: canSkip && skip };
  return (
    <Dialog
      title={list ? `Edit ${list.name}` : "Add access list"}
      submit={list ? "Save" : "Add"}
      onClose={onClose}
      onSubmit={async () => {
        await api.saveAccessList(
          {
            name,
            rules: rules.map(({ action, source }) => ({ action, source })),
            users: users.map(({ name, password }) => ({ name, ...(password ? { password } : {}) })),
            skip_password: result.skip_password,
          },
          list?.id,
        );
        await reload();
      }}
    >
      <Field label="Name">
        {(p) => <input {...p} value={name} onChange={(e) => setName(e.target.value)} required maxLength={100} placeholder="Home network" autoComplete="off" autoFocus />}
      </Field>
      <fieldset>
        <legend>Addresses</legend>
        <p className="hint">
          The first rule that fits decides. With an "allow" rule, all others are refused. Networks look like <code>192.168.1.0/24</code>.
        </p>
        {rules.map((rule, i) => (
          <div className="pair" key={rule.key}>
            <select
              aria-label={`Rule ${i + 1}`}
              value={rule.action}
              onChange={(e) => setRules(change(rules, rule.key, { action: e.target.value as "allow" | "deny" }))}
            >
              <option value="allow">Allow</option>
              <option value="deny">Refuse</option>
            </select>
            <input
              aria-label={`Address of rule ${i + 1}`}
              value={rule.source}
              onChange={(e) => setRules(change(rules, rule.key, { source: e.target.value }))}
              required
              placeholder="192.168.1.0/24"
              autoComplete="off"
              spellCheck={false}
            />
            <button type="button" onClick={() => setRules(rules.filter((r) => r.key !== rule.key))} aria-label={`Remove rule ${i + 1}`}>
              Remove
            </button>
          </div>
        ))}
        <button type="button" onClick={() => setRules([...rules, { action: "allow", source: "", key: ++lastKey }])}>
          Add address
        </button>
      </fieldset>
      <fieldset>
        <legend>Users</legend>
        <p className="hint">The browser asks for a name and password. Use this with HTTPS, or others on the network can read them. TCP services cannot ask.</p>
        {users.map((user, i) => (
          <div className="pair even" key={user.key}>
            <input
              aria-label={`Name of user ${i + 1}`}
              value={user.name}
              onChange={(e) => setUsers(change(users, user.key, { name: e.target.value }))}
              readOnly={user.old}
              required
              placeholder="Name"
              autoComplete="off"
              autoCapitalize="none"
              spellCheck={false}
            />
            <input
              type="password"
              aria-label={`Password of user ${i + 1}`}
              value={user.password}
              onChange={(e) => setUsers(change(users, user.key, { password: e.target.value }))}
              required={!user.old}
              minLength={8}
              placeholder={user.old ? "Unchanged" : "Password"}
              autoComplete="new-password"
            />
            <button type="button" onClick={() => setUsers(users.filter((u) => u.key !== user.key))} aria-label={`Remove user ${i + 1}`}>
              Remove
            </button>
          </div>
        ))}
        <button type="button" onClick={() => setUsers([...users, { name: "", password: "", old: false, key: ++lastKey }])}>
          Add user
        </button>
      </fieldset>
      {canSkip && (
        <Check
          label="Allowed addresses need no password"
          hint="Everyone else gets in with one. Good for a service that you also use away from home."
          checked={skip}
          onChange={setSkip}
        />
      )}
      {(rules.length > 0 || users.length > 0) && <p role="status">{describe(result)}</p>}
    </Dialog>
  );
}

/** Chooses the access list of a host or service. */
export function AccessField({ lists, value, onChange, tcp }: { lists: AccessList[]; value: number; onChange: (id: number) => void; tcp?: boolean }) {
  return (
    <Field label="Who can use it" hint={lists.length === 0 && "To limit this, add an access list first."}>
      {(p) => (
        <select {...p} value={value} onChange={(e) => onChange(Number(e.target.value))}>
          <option value={0}>Everyone</option>
          {lists.map((l) => (
            <option key={l.id} value={l.id} disabled={tcp && l.users.length > 0}>
              {l.name}
            </option>
          ))}
        </select>
      )}
    </Field>
  );
}
