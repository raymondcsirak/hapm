import { CircleCheck, History as HistoryIcon, KeyRound, LayoutGrid, Plus, Settings as SettingsIcon, ShieldCheck, TriangleAlert, X } from "lucide-react";
import { type ReactNode, useCallback, useEffect, useLayoutEffect, useRef, useState } from "react";
import { Access } from "./Access";
import { ApiError, api } from "./api";
import { AppPage } from "./AppPage";
import { AppDialog, Home } from "./Apps";
import { Login, Setup } from "./Auth";
import { Certificates } from "./Certificates";
import { History } from "./History";
import { type App as AppView, servers, trouble } from "./model";
import { Settings } from "./Settings";
import { closeToast, start, type Toast as ToastState, undo, useStore } from "./store";
import { AppIcon, ErrorText, Light, Logo, message, morph } from "./ui";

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
  const logout = useCallback(() => setSession({ state: "login" }), []);

  switch (session.state) {
    case "loading":
      return session.error ? (
        <main className="gate">
          <div className="glass">
            <ErrorText>{session.error}</ErrorText>
            <button onClick={check}>Try again</button>
          </div>
        </main>
      ) : null;
    case "setup":
      return <Setup onDone={check} />;
    case "login":
      return <Login onDone={check} />;
    case "in":
      return <Main username={session.username} version={session.version} onSessionLost={logout} />;
  }
}

const pages = {
  certificates: { title: "Certificates", icon: ShieldCheck },
  access: { title: "Access lists", icon: KeyRound },
  history: { title: "History", icon: HistoryIcon },
  settings: { title: "Settings", icon: SettingsIcon },
};
type Page = keyof typeof pages;

const current = () => location.hash.slice(1);

function Main({ username, version, onSessionLost }: { username: string; version: string; onSessionLost: () => void }) {
  const { loaded, views, toast, warnings, error } = useStore();
  const [hash, setHash] = useState(current);
  const [adding, setAdding] = useState(false);
  const [full, setFull] = useState(false);
  useEffect(() => start(onSessionLost), [onSessionLost]);
  useEffect(() => {
    const onHash = () =>
      morph(() => {
        setFull(false);
        setHash(current());
        scrollTo(0, 0);
      });
    const onKey = (e: KeyboardEvent) => {
      if (!(e.metaKey || e.ctrlKey) || e.shiftKey || e.key.toLowerCase() !== "z" || (e.target as Element).closest?.("input,textarea,dialog")) return;
      e.preventDefault();
      undo();
    };
    addEventListener("hashchange", onHash);
    addEventListener("keydown", onKey);
    return () => {
      removeEventListener("hashchange", onHash);
      removeEventListener("keydown", onKey);
    };
  }, []);

  const app = views.find((a) => hash === `app/${a.id}`);
  const page = Object.hasOwn(pages, hash) ? (hash as Page) : undefined;
  const add = () => setAdding(true);
  return (
    <div className="shell">
      <Sidebar apps={views} at={app || page ? hash : "apps"} onAdd={add} />
      <main key={app || page ? hash : "apps"} className={full ? "covered" : undefined}>
        <ErrorText>{error}</ErrorText>
        {warnings.map((warning) => (
          <p key={warning} className="warning" role="alert">
            {warning}
          </p>
        ))}
        {page === "settings" ? (
          <Settings username={username} version={version} onLogout={onSessionLost} />
        ) : !loaded ? null : page === "certificates" ? (
          <Certificates />
        ) : page === "access" ? (
          <Access />
        ) : page === "history" ? (
          <History />
        ) : app ? (
          <AppPage app={app} full={full} setFull={setFull} />
        ) : (
          <Home apps={views} onAdd={add} />
        )}
      </main>
      {adding && <AppDialog onClose={() => setAdding(false)} />}
      {toast && <Toast key={`${toast.id}${toast.state}`} toast={toast} />}
    </div>
  );
}

function Sidebar({ apps, at, onAdd }: { apps: AppView[]; at: string; onAdd: () => void }) {
  const nav = useRef<HTMLElement>(null);
  const pill = useRef<HTMLElement>(null);
  // One highlight that glides to where you are.
  useLayoutEffect(() => {
    const place = () => {
      const link = nav.current?.querySelector<HTMLElement>("[aria-current]");
      if (link && pill.current) Object.assign(pill.current.style, { translate: `${link.offsetLeft}px ${link.offsetTop}px`, width: `${link.offsetWidth}px`, height: `${link.offsetHeight}px` });
    };
    place();
    addEventListener("resize", place);
    return () => removeEventListener("resize", place);
  });
  const link = (to: string, title: string, icon: ReactNode, light?: ReactNode) => (
    <a key={to} href={`#${to}`} title={title} aria-current={at === to ? "page" : undefined}>
      {icon}
      <span>{title}</span>
      {light}
    </a>
  );
  return (
    <nav className="sidebar" ref={nav} aria-label="Main">
      <i className="pill" ref={pill} aria-hidden />
      <div className="brand">
        <Logo />
        <span>HAPM</span>
      </div>
      {link("apps", "Apps", <LayoutGrid size={19} strokeWidth={1.8} />)}
      <div className="applist">
        {apps.map((a) => link(`app/${a.id}`, a.name, <AppIcon name={a.icon} size={18} />, <Light state={trouble(a) ? "down" : servers(a).length ? "up" : "off"} />))}
        <button onClick={onAdd} title="New app">
          <Plus size={18} />
          <span>New app</span>
        </button>
      </div>
      <div className="rest">
        {(Object.keys(pages) as Page[]).map((p) => {
          const { title, icon: Icon } = pages[p];
          return link(p, title, <Icon size={18} strokeWidth={1.8} />);
        })}
      </div>
    </nav>
  );
}

function Toast({ toast }: { toast: ToastState }) {
  const { state, text } = toast;
  useEffect(() => {
    if (state === "busy") return;
    const timer = setTimeout(closeToast, state === "error" ? 15_000 : 6500);
    return () => clearTimeout(timer);
  }, [state]);
  return (
    <div className={`toast glass ${state}`} role={state === "error" ? "alert" : "status"}>
      {state === "busy" ? <i className="spinner" /> : state === "error" ? <TriangleAlert size={19} /> : <CircleCheck size={19} />}
      <span>{text}</span>
      {toast.undo !== undefined && (
        <button className="link" onClick={undo}>
          Undo
        </button>
      )}
      <button className="icon" onClick={closeToast} aria-label="Dismiss">
        <X size={16} />
      </button>
    </div>
  );
}
