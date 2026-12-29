// Everything the UI knows, and how it stays up to date.
import { useSyncExternalStore } from "react";
import { type AccessList, ApiError, api, type Apply, type Certificate, type DNSAccount, type SavedApp, type Status, type TrafficData } from "./api";
import { sample } from "./live";
import { type App, type Draft, view } from "./model";

export type Toast = { id: number; state: "busy" | "done" | "error"; text: string; undo?: number };

type State = {
  loaded: boolean;
  apps: SavedApp[];
  /** The apps as the map shows them, with the live state and the draft. */
  views: App[];
  applies: Apply[];
  accessLists: AccessList[];
  certificates: Certificate[];
  dnsAccounts: DNSAccount[];
  status?: Status;
  traffic?: TrafficData;
  warnings: string[];
  draft?: Draft;
  toast?: Toast;
  /** Why the last update failed. */
  error: string;
};

const empty: State = { loaded: false, apps: [], views: [], applies: [], accessLists: [], certificates: [], dnsAccounts: [], warnings: [], error: "" };
let state = empty;
const listeners = new Set<() => void>();
export const getState = () => state;
export function set(next: Partial<State>) {
  state = { ...state, ...next };
  if (["apps", "status", "certificates", "accessLists", "draft"].some((k) => k in next)) {
    state.views = state.apps.map((a) => view(a, state.status, state.certificates, state.accessLists, state.draft));
  }
  listeners.forEach((l) => l());
}
export const useStore = () => useSyncExternalStore((l) => (listeners.add(l), () => listeners.delete(l)), getState);

const message = (e: unknown) => (e instanceof Error ? e.message : String(e));
let onSessionLost = () => {};
const failed = (e: unknown) => {
  if (e instanceof ApiError && e.status === 401) onSessionLost();
  else set({ error: message(e) });
};

/** Reads everything again, and returns whether that worked. Pages that save by themselves call it after a change. */
export async function reload(also: Partial<State> = {}) {
  try {
    const [apps, applies, accessLists, dnsAccounts, certificates] = await Promise.all([api.apps(), api.applies(), api.accessLists(), api.dnsAccounts(), api.certificates()]);
    if (running > 1) set({ applies, ...also }); // the next change is already on the map
    else set({ apps, applies, accessLists, dnsAccounts, certificates, loaded: true, error: "", ...also });
    return true;
  } catch (e) {
    failed(e);
    return e instanceof ApiError && e.status === 401; // the login page takes over
  }
}

async function loadStatus() {
  try {
    const status = await api.status();
    sample(status);
    // Someone else may have changed something, or the last try failed.
    if (!running && (state.error || (state.status && state.status.worker !== status.worker))) void reload();
    set({ status, error: "" });
  } catch (e) {
    set({ status: undefined }); // old health would be misleading
    failed(e);
  }
}
const loadRest = () =>
  Promise.all([api.certificates(), api.warnings()]).then(([certificates, warnings]) => set({ certificates, warnings }), failed);
const loadTraffic = () => api.traffic().then((traffic) => set({ traffic }), failed);

export const STATUS_EVERY = 2000;

/** Keeps the store up to date until the returned function is called. */
export function start(sessionLost: () => void) {
  onSessionLost = sessionLost;
  state = empty;
  void reload();
  const every = (ms: number, load: () => Promise<unknown>) => {
    let busy = false;
    const run = () => {
      if (busy || document.hidden) return;
      busy = true;
      void load().finally(() => (busy = false));
    };
    run();
    const timer = setInterval(run, ms);
    return () => clearInterval(timer);
  };
  const stop = [every(STATUS_EVERY, loadStatus), every(5000, loadRest), every(10_000, loadTraffic)];
  return () => stop.forEach((s) => s());
}

// --- Changes ----------------------------------------------------------------

let toasts = 0;
export const closeToast = () => set({ toast: undefined });

let queue: Promise<unknown> = Promise.resolve();
let running = 0;

/**
 * Sends a change, one at a time. The edit shows its result right away, and goes
 * away again if HAProxy refuses it. Returns what is wrong, or nothing. With
 * quiet, the caller shows that. The draft goes when its real block arrives.
 */
export function save(request: () => Promise<unknown>, edit?: (apps: SavedApp[]) => SavedApp[], quiet?: boolean): Promise<string | undefined> {
  running++;
  const id = ++toasts;
  set({ toast: { id, state: "busy", text: "Checking with HAProxy…" }, ...(edit ? { apps: edit(state.apps) } : {}) });
  const result = queue.then(async () => {
    try {
      await request();
      // The change is live, so the page must show it.
      while (!(await reload(quiet ? { draft: undefined } : {}))) await new Promise((resolve) => setTimeout(resolve, 1000));
      const last = state.applies[0];
      set({ toast: { id, state: "done", text: last?.action ?? "Saved", undo: state.applies.find((a) => a.undo)?.id } });
    } catch (e) {
      if (e instanceof ApiError && e.status === 401) onSessionLost();
      await reload();
      set({ toast: quiet ? undefined : { id, state: "error", text: message(e) } });
      return message(e);
    } finally {
      running--;
    }
  });
  queue = result;
  return result;
}

/** Takes back the last change, and then the one before it. */
export function undo() {
  const last = state.applies.find((a) => a.undo);
  if (last && !running) void save(() => api.undo(last.id));
}
