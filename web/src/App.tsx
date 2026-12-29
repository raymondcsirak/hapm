import { useCallback, useEffect, useState } from "react";
import { Access } from "./Access";
import { ApiError, type AccessList, api, type Backend, type BackendStatus, type Certificate, type DNSAccount, type Host, type Service } from "./api";
import { Login, Setup } from "./Auth";
import { Backends } from "./Backends";
import { Certificates } from "./Certificates";
import { History } from "./History";
import { Hosts } from "./Hosts";
import { Services } from "./Services";
import { Settings } from "./Settings";
import { Traffic } from "./Traffic";
import { ErrorText, Logo, message } from "./ui";

type Session = { state: "loading" | "setup" | "login"; error?: string } | { state: "in"; username: string; version: string };

export function App() {
  const [session, setSession] = useState<Session>({ state: "loading" });
  const check = useCallback(async () => {
    try {
      if (await api.setupNeeded()) return setSession({ state: "setup" });
      setSession({ state: "in", ...(await api.me()) });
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
      return <Main username={session.username} version={session.version} onSessionLost={() => setSession({ state: "login" })} />;
  }
}

type Saved = Pick<Data, "hosts" | "services" | "backends" | "accessLists" | "dnsAccounts">;

export type Data = {
  hosts: Host[];
  backends: Backend[];
  services: Service[];
  accessLists: AccessList[];
  certificates: Certificate[];
  dnsAccounts: DNSAccount[];
  status: BackendStatus[];
  /** Call after every change. */
  reload: () => Promise<void>;
};

const pages = { hosts: "Hosts", services: "TCP services", backends: "Backends", access: "Access", certificates: "Certificates", traffic: "Traffic", history: "History", settings: "Settings" };
type Page = keyof typeof pages;

const currentPage = (): Page => {
  const name = location.hash.slice(1);
  return Object.hasOwn(pages, name) ? (name as Page) : "hosts";
};

function Main({ username, version, onSessionLost }: { username: string; version: string; onSessionLost: () => void }) {
  const [page, setPage] = useState(currentPage);
  const [saved, setSaved] = useState<Saved>();
  const [certificates, setCertificates] = useState<Certificate[]>([]);
  const [status, setStatus] = useState<BackendStatus[]>([]);
  const [warnings, setWarnings] = useState<string[]>([]);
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
      const [status, certificates, warnings] = await Promise.all([api.status(), api.certificates(), api.warnings()]);
      setWarnings(warnings);
      setStatus(status.backends);
      setCertificates(certificates);
      setError("");
    } catch (e) {
      setStatus([]); // old health would be misleading
      failed(e);
    }
  }, [failed]);
  const reload = useCallback(async () => {
    try {
      const [hosts, services, backends, accessLists, dnsAccounts] = await Promise.all([api.hosts(), api.services(), api.backends(), api.accessLists(), api.dnsAccounts()]);
      setSaved({ hosts, services, backends, accessLists, dnsAccounts });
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

  const data = saved && { ...saved, certificates, status, reload };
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
        {warnings.map((warning) => (
          <p key={warning} className="warning" role="alert">
            {warning}
          </p>
        ))}
        {data && page === "hosts" && <Hosts {...data} />}
        {data && page === "backends" && <Backends {...data} />}
        {data && page === "access" && <Access {...data} />}
        {data && page === "certificates" && <Certificates {...data} />}
        {data && page === "services" && <Services {...data} />}
        {data && page === "traffic" && <Traffic {...data} />}
        {data && page === "history" && <History {...data} />}
        {page === "settings" && <Settings username={username} version={version} onLogout={onSessionLost} />}
      </main>
    </>
  );
}
