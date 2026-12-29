import createClient from "openapi-fetch";
import type { components, paths } from "./schema";

type Schemas = components["schemas"];
export type Backend = Required<Schemas["Backend"]>;
export type Server = Schemas["Server"];
export type Host = Schemas["Host"];
export type HostInput = Schemas["HostInput"];
export type BackendInput = Schemas["Backend"];
export type Balance = Backend["balance"];
/** An app as it is saved. The map shows an App, which has more. */
export type SavedApp = Omit<Schemas["App"], "backends"> & { backends: Backend[] };
export type Status = Awaited<ReturnType<typeof api.status>>;
/** How to prove a domain to Let's Encrypt. */
export type Check = { challenge: Schemas["Challenge"]; dns_credential_id?: number };
export type Certificate = Schemas["Certificate"];
export type DNSAccount = Schemas["DNSCredential"];
export type DNSProvider = Schemas["DNSProvider"];
type Body<P extends keyof paths> = paths[P] extends { post: { requestBody: { content: { "application/json": infer B } } } } ? B : never;
export type AccessList = Schemas["AccessList"];
export type Redirect = Required<Schemas["Redirect"]>;
export type Service = Schemas["Service"];
export type TrafficData = Awaited<ReturnType<typeof api.traffic>>;
export type User = Schemas["User"];
export type Activity = Schemas["Activity"];
export type Apply = Schemas["Apply"];

export class ApiError extends Error {
  constructor(
    readonly status: number,
    message: string,
  ) {
    super(message);
  }
}

const client = createClient<paths>({ baseUrl: "/api/v1" });

/** The revision that this page shows. A change is refused if there was another one since. */
let revision = "";
export const getRevision = () => Number(revision);
const REVISION = "HAPM-Revision";
client.use({
  onRequest({ request }) {
    if (request.method !== "GET" && revision) request.headers.set(REVISION, revision);
  },
  onResponse({ request, response }) {
    if (request.method !== "GET") revision = response.headers.get(REVISION) ?? revision;
  },
});

async function unwrap<T>(request: Promise<{ data?: T; error?: { error: string }; response: Response }>): Promise<T> {
  let result;
  try {
    result = await request;
  } catch {
    throw new ApiError(0, "HAPM does not answer. Your sites keep running without it.");
  }
  if (!result.response.ok) {
    throw new ApiError(result.response.status, result.error?.error || `The request failed (${result.response.status}).`);
  }
  return result.data as T;
}

const id = (value: number) => ({ params: { path: { id: value } } });

export const api = {
  setupNeeded: async () => (await unwrap(client.GET("/setup"))).needed,
  setup: (token: string, username: string, password: string) =>
    unwrap(client.POST("/setup", { body: { token, username, password } })),
  login: (username: string, password: string) => unwrap(client.POST("/login", { body: { username, password } })),
  logout: () => unwrap(client.POST("/logout")),
  me: () => unwrap(client.GET("/me")),
  changePassword: (current: string, next: string) =>
    unwrap(client.PUT("/password", { body: { current, new: next } })),

  users: () => unwrap(client.GET("/users")),
  addUser: (username: string, password: string) => unwrap(client.POST("/users", { body: { username, password } })),
  deleteUser: (userId: number) => unwrap(client.DELETE("/users/{id}", id(userId))),
  activity: () => unwrap(client.GET("/activity")),
  backup: (password: string, backup_password: string) =>
    unwrap(client.POST("/backup", { body: { password, backup_password }, parseAs: "blob" })),
  restore: (file: File, backup_password: string, token?: string) => {
    const form = new FormData();
    form.set("backup_password", backup_password);
    form.set("file", file);
    return unwrap(
      client.POST("/restore", {
        params: { header: token === undefined ? {} : { "X-Setup-Token": token } },
        body: { file: file.name, backup_password },
        bodySerializer: () => form,
      }),
    );
  },

  /** Call show once the page shows these apps. */
  apps: async () => {
    const request = client.GET("/apps");
    const apps = (await unwrap(request)) as SavedApp[];
    const { response } = await request;
    return { apps, show: () => void (revision = response.headers.get(REVISION) ?? "") };
  },
  saveApp: (name: string, icon: string, appId?: number) =>
    appId
      ? unwrap(client.PUT("/apps/{id}", { ...id(appId), body: { name, icon } }))
      : unwrap(client.POST("/apps", { body: { name, icon } })),
  deleteApp: (appId: number) => unwrap(client.DELETE("/apps/{id}", id(appId))),
  saveLayout: (appId: number, layout: SavedApp["layout"]) => unwrap(client.PUT("/apps/{id}/layout", { ...id(appId), body: layout })),

  saveHost: (host: HostInput, hostId?: number) =>
    hostId
      ? unwrap(client.PUT("/hosts/{id}", { ...id(hostId), body: host }))
      : unwrap(client.POST("/hosts", { body: host })),
  deleteHost: (hostId: number) => unwrap(client.DELETE("/hosts/{id}", id(hostId))),

  saveBackend: (backend: BackendInput, backendId?: number) =>
    backendId
      ? unwrap(client.PUT("/backends/{id}", { ...id(backendId), body: backend }))
      : unwrap(client.POST("/backends", { body: backend })),
  deleteBackend: (backendId: number) => unwrap(client.DELETE("/backends/{id}", id(backendId))),

  /** Port 0 stands for none. */
  saveService: ({ port, ...rest }: Body<"/services">, serviceId?: number) => {
    const body = port ? { ...rest, port } : rest;
    return serviceId ? unwrap(client.PUT("/services/{id}", { ...id(serviceId), body })) : unwrap(client.POST("/services", { body }));
  },
  deleteService: (serviceId: number) => unwrap(client.DELETE("/services/{id}", id(serviceId))),

  accessLists: () => unwrap(client.GET("/access-lists")),
  saveAccessList: (body: Body<"/access-lists">, listId?: number) =>
    listId
      ? unwrap(client.PUT("/access-lists/{id}", { ...id(listId), body }))
      : unwrap(client.POST("/access-lists", { body })),
  deleteAccessList: (listId: number) => unwrap(client.DELETE("/access-lists/{id}", id(listId))),

  certificates: () => unwrap(client.GET("/certificates")),
  requestCertificate: (body: Body<"/certificates">) => unwrap(client.POST("/certificates", { body })),
  uploadCertificate: (body: Body<"/certificates/upload">, certificateId?: number) =>
    certificateId
      ? unwrap(client.PUT("/certificates/{id}/upload", { ...id(certificateId), body }))
      : unwrap(client.POST("/certificates/upload", { body })),
  retryCertificate: (certificateId: number) => unwrap(client.POST("/certificates/{id}/retry", id(certificateId))),
  deleteCertificate: (certificateId: number) => unwrap(client.DELETE("/certificates/{id}", id(certificateId))),

  dnsProviders: () => unwrap(client.GET("/dns-providers")),
  dnsAccounts: () => unwrap(client.GET("/dns-credentials")),
  saveDNSAccount: (body: Body<"/dns-credentials">, accountId?: number) =>
    accountId
      ? unwrap(client.PUT("/dns-credentials/{id}", { ...id(accountId), body }))
      : unwrap(client.POST("/dns-credentials", { body })),
  deleteDNSAccount: (accountId: number) => unwrap(client.DELETE("/dns-credentials/{id}", id(accountId))),

  warnings: () => unwrap(client.GET("/warnings")),
  status: () => unwrap(client.GET("/status")),
  traffic: () => unwrap(client.GET("/traffic")),
  applies: () => unwrap(client.GET("/applies")),
  undo: (applyId: number) => unwrap(client.POST("/applies/{id}/undo", id(applyId))),
  rollback: (applyId: number) => unwrap(client.POST("/applies/{id}/rollback", id(applyId))),
};
