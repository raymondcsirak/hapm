import { Undo2 } from "lucide-react";
import { useState } from "react";
import { api, type Apply } from "./api";
import { save, undo, useStore } from "./store";
import { Dialog } from "./ui";

const time = new Intl.DateTimeFormat(undefined, { dateStyle: "medium", timeStyle: "short" });

export function History() {
  const { applies, apps } = useStore();
  const [target, setTarget] = useState<Apply>();
  const live = applies.find((a) => !a.error);
  const last = applies.find((a) => a.undo);
  return (
    <>
      <div className="title top">
        <h1>History</h1>
        {last && (
          <button onClick={undo} title={`Undo “${last.action}”`}>
            <Undo2 size={17} /> Undo the last change
          </button>
        )}
      </div>
      {applies.length === 0 && <p className="glass block empty">Every change to your apps shows up here, and you can go back to any of them.</p>}
      {applies.length > 0 && (
        <ul className="glass block rows">
          {applies.map((a) => (
            <li key={a.id}>
              <div className="from">
                <strong>{a.action}</strong>
                <span className="quiet">
                  {[apps.find((o) => o.id === a.app_id)?.name, `Change ${a.id}`, time.format(new Date(a.time)), a.username].filter(Boolean).join(", ")}
                </span>
                {a.error && (
                  <details>
                    <summary className="error">Not applied</summary>
                    <pre>{a.error}</pre>
                  </details>
                )}
              </div>
              {a === live ? (
                <span className="state good">Live now</span>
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
      )}
      {target && (
        <Dialog
          title={`Go back to change ${target.id}?`}
          submit="Go back"
          onClose={() => setTarget(undefined)}
          onSubmit={async () => {
            const wrong = await save(() => api.rollback(target.id), undefined, true);
            if (wrong) throw new Error(wrong);
          }}
        >
          <p>
            All apps return to how they were right after “{target.action}” on {time.format(new Date(target.time))}. This is a change too, so
            you can undo it.
          </p>
        </Dialog>
      )}
    </>
  );
}
