// SPDX-License-Identifier: Apache-2.0
//
// Seafield Cluster lifecycle check, schema 1.
//
// A lifecycle script is one ES module (one file). Its default export is the
// check function. It runs on QuickJS inside WebAssembly with no files, no
// network and no environment; it meets the containers only through `probe`.
// `import` is not accepted yet, not even inside a comment (the script is
// refused with INVALID_FIELD), so a script names these types through the
// global SfcLifecycle namespace:
//
//   /// <reference path="lifecycle.d.ts" />
//   /** @type {SfcLifecycle.Check} */
//   export default async function check(req, probe) {
//     const r = await probe.healthz({ service: "web", port: 8080, path: "/readyz", expect: [200] });
//     return r.match ? { status: "pass" } : { status: "fail", reason: "not-ready" };
//   }

export type Phase = "startup" | "readiness" | "liveness" | "shutdown" | "exit";
export type Status = "pass" | "fail" | "unknown";

/** One container the check looks at. */
export interface Target {
  service: string;
  taskKey: string;
  generation: number;
  revision: number;
  /** Docker instance stamp, when known. */
  startedAt?: string;
}

/** What one run of the check is about. */
export interface Request {
  runId: string;
  phase: Phase;
  tenant: string;
  app: string;
  /** The check's id in app.yaml. */
  checker: string;
  targets: Target[];
  /** Only for phase "exit": the end the check is asked about. */
  exit?: { code: number; oomKilled: boolean; uptimeMs: number; attempt: number; firstExitAt: number };
  /** The check's `parameters` from app.yaml. */
  parameters: Record<string, string>;
  /** Unix milliseconds after which the run is stopped and counts as unknown. */
  deadline: number;
}

/** What the check returns. `reason` defaults to `status`. */
export interface Result {
  status: Status;
  /** Short public code, such as "endpoint-not-ready". Never put secrets or probe data here. */
  reason?: string;
}

export interface HealthzQuery {
  service: string;
  port?: number;
  path?: string;
  method?: string;
  tls?: boolean;
  /** Status codes that count as a match. */
  expect?: number[];
  maxBytes?: number;
}
export interface HealthzResult {
  statusCode: number;
  match: boolean;
}

export interface ConnectQuery {
  service: string;
  port: number;
  /** Bytes to send after connecting; a string is sent as UTF-8. */
  send?: string | Uint8Array | number[];
  /** Exact number of response bytes to read, or 0 to only connect and send. */
  readBytes?: number;
  /** Only for phase "exit": the service is of another app, or a cluster name. */
  app?: string;
  name?: string;
}
export interface ConnectResult {
  connected: boolean;
  data: Uint8Array;
}

export interface ExecQuery {
  service: string;
  argv: string[];
  maxBytes?: number;
}
export interface ExecResult {
  exited: boolean;
  exitCode: number;
  stdout: Uint8Array;
  truncated: boolean;
}

export interface FileQuery {
  service: string;
  /** Absolute, clean path inside the container. */
  path: string;
  kind: "any" | "regular" | "directory";
  /** Expected sha256 of the content, 64 hex characters (kind "regular", needs maxBytes up to 1MiB). */
  digest?: string;
  maxBytes?: number;
}
export interface FileResult {
  exists: boolean;
  match: boolean;
  kind: string;
  mode: number;
}

export interface DependencyQuery {
  service: string;
  condition: "service_started" | "service_healthy" | "service_completed_successfully";
}
export interface DependencyResult {
  status: Status;
  generation: number;
  revision: number;
}

/**
 * The only way out of the sandbox. Each probe needs its capability in the
 * tenant's lifecycle policy (`execution.capabilities`). A failed probe throws
 * an Error whose message is a fixed code such as "probe-healthz-failed".
 */
export interface Probe {
  healthz(q: HealthzQuery): Promise<HealthzResult>;
  connect(q: ConnectQuery): Promise<ConnectResult>;
  exec(q: ExecQuery): Promise<ExecResult>;
  file(q: FileQuery): Promise<FileResult>;
  dependency(q: DependencyQuery): Promise<DependencyResult>;
  /** Only for phase "exit", which has just this and connect. */
  resolve(q: ServiceName): Promise<{ found: boolean }>;
}

/** A service of this app or of \`app\`, or in place of both a cluster name. */
export interface ServiceName {
  app?: string;
  service?: string;
  name?: string;
}

/** An async function (a plain function that returns a Result also runs). */
export type Check = (req: Request, probe: Probe) => Promise<Result>;

type LifecycleCheck = Check;
type LifecycleRequest = Request;
type LifecycleResult = Result;
type LifecycleProbe = Probe;

declare global {
  /** The same types for a script, which cannot use import. */
  namespace SfcLifecycle {
    type Check = LifecycleCheck;
    type Request = LifecycleRequest;
    type Result = LifecycleResult;
    type Probe = LifecycleProbe;
  }
}
