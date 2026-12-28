import { useEffect, useState } from "react";
import type { Data } from "./App";
import { api, type Apply } from "./api";
import { Dialog, ErrorText, message } from "./ui";

const time = new Intl.DateTimeFormat(undefined, { dateStyle: "medium", timeStyle: "short" });

export function History({ reload }: Data) {
  const [applies, setApplies] = useState<Apply[]>();
  const [error, setError] = useState("");
  const [target, setTarget] = useState<Apply>();
  const load = async () => {
    try {
      setApplies(await api.applies());
      setError("");
    } catch (e) {
      setError(message(e));
    }
  };
  useEffect(() => void load(), []);
  const live = applies?.find((a) => !a.error);
  return (
    <>
      <div className="title">
        <h1>History</h1>
      </div>
      <ErrorText>{error}</ErrorText>
      {applies?.length === 0 && <p className="empty">Every change to hosts and backends shows up here, and you can go back to any of them.</p>}
      <ul className="history">
        {applies?.map((a) => (
          <li key={a.id}>
            <div>
              <strong>{a.action}</strong>
              <span className="quiet">
                Change {a.id}, {time.format(new Date(a.time))}, {a.username}
              </span>
              {a.error && (
                <details>
                  <summary className="error">Not applied</summary>
                  <pre>{a.error}</pre>
                </details>
              )}
            </div>
            {a === live ? (
              <span className="live">Live now</span>
            ) : (
              !a.error && (
                <button onClick={() => setTarget(a)} aria-label={`Go back to change ${a.id}`}>
                  Go back to this
                </button>
              )
            )}
          </li>
        ))}
      </ul>
      {target && (
        <Dialog
          title={`Go back to change ${target.id}?`}
          submit="Go back"
          onClose={() => setTarget(undefined)}
          onSubmit={async () => {
            await api.rollback(target.id);
            await Promise.all([reload(), load()]);
          }}
        >
          <p>
            All hosts and backends return to how they were right after “{target.action}” on {time.format(new Date(target.time))}. This
            is a change too, so you can undo it here.
          </p>
        </Dialog>
      )}
    </>
  );
}
