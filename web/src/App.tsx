import { useCallback, useEffect, useState } from "react";
import { Account } from "./Account";
import { ApiError, api, type Backend, type BackendStatus, type Host } from "./api";
import { Login, Setup } from "./Auth";
import { Backends } from "./Backends";
import { History } from "./History";
import { Hosts } from "./Hosts";
import { ErrorText, Logo, message } from "./ui";

type Session = { state: "loading" | "setup" | "login"; error?: string } | { state: "in"; username: string };

export function App() {
  const [session, setSession] = useState<Session>({ state: "loading" });
  const check = useCallback(async () => {
    try {
      if (await api.setupNeeded()) return setSession({ state: "setup" });
      setSession({ state: "in", username: (await api.me()).username });
    } catch (e) {
      if (e instanceof ApiError && e.status === 401) setSession({ state: "login" });
      else setSession({ state: "loading", error: message(e) });
    }
  }, []);
  useEffect(() => void check(), [check]);

  switch (session.state) {
    case "loading":
      return session.error ? (
        <main className="gate">
          <ErrorText>{session.error}</ErrorText>
          <button onClick={check}>Try again</button>
        </main>
      ) : null;
    case "setup":
      return <Setup onDone={check} />;
    case "login":
      return <Login onDone={check} />;
    case "in":
      return <Main username={session.username} onSessionLost={() => setSession({ state: "login" })} />;
  }
}

export type Data = {
  hosts: Host[];
  backends: Backend[];
  status: BackendStatus[];
  /** Call after every change. */
  reload: () => Promise<void>;
};

const pages = { hosts: "Hosts", backends: "Backends", history: "History", account: "Account" };
type Page = keyof typeof pages;

const currentPage = (): Page => {
  const name = location.hash.slice(1);
  return Object.hasOwn(pages, name) ? (name as Page) : "hosts";
};

function Main({ username, onSessionLost }: { username: string; onSessionLost: () => void }) {
  const [page, setPage] = useState(currentPage);
  const [saved, setSaved] = useState<{ hosts: Host[]; backends: Backend[] }>();
  const [status, setStatus] = useState<BackendStatus[]>([]);
  const [error, setError] = useState("");

  const failed = useCallback(
    (e: unknown) => {
      if (e instanceof ApiError && e.status === 401) onSessionLost();
      else setError(message(e));
    },
    [onSessionLost],
  );
  const loadStatus = useCallback(async () => {
    try {
      setStatus(await api.status());
      setError("");
    } catch (e) {
      setStatus([]); // old health would be misleading
      failed(e);
    }
  }, [failed]);
  const reload = useCallback(async () => {
    try {
      const [hosts, backends] = await Promise.all([api.hosts(), api.backends()]);
      setSaved({ hosts, backends });
    } catch (e) {
      return failed(e);
    }
    await loadStatus();
  }, [failed, loadStatus]);

  useEffect(() => {
    void reload();
    const timer = setInterval(() => document.hidden || void loadStatus(), 3000);
    const onHash = () => setPage(currentPage());
    addEventListener("hashchange", onHash);
    return () => {
      clearInterval(timer);
      removeEventListener("hashchange", onHash);
    };
  }, [reload, loadStatus]);

  const data = saved && { ...saved, status, reload };
  return (
    <>
      <header>
        <span className="brand">
          <Logo /> HAPM
        </span>
        <nav>
          {Object.entries(pages).map(([name, title]) => (
            <a key={name} href={`#${name}`} aria-current={name === page ? "page" : undefined}>
              {title}
            </a>
          ))}
        </nav>
      </header>
      <main>
        <ErrorText>{error}</ErrorText>
        {data && page === "hosts" && <Hosts {...data} />}
        {data && page === "backends" && <Backends {...data} />}
        {data && page === "history" && <History {...data} />}
        {page === "account" && <Account username={username} onLogout={onSessionLost} />}
      </main>
    </>
  );
}
