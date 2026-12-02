/** Process integration only. Scheduling, persistence and updates belong to Go. */
import { spawn, type ChildProcessWithoutNullStreams } from "node:child_process";
import { resolve } from "node:path";
import { inspect, TextDecoder } from "node:util";

export type MaybePromise<T> = T | PromiseLike<T>;
export type ContextInput =
  | { summary: string; fields?: never }
  | { fields: Record<string, unknown>; summary?: never };
export type FeedItem = Readonly<Record<string, unknown>>;
export interface Feed extends Readonly<Record<string, unknown>> {
  readonly items: readonly FeedItem[];
}
export interface CallbackContext {
  readonly deadlineAt: number;
  readonly signal: AbortSignal;
  readonly cancelled: boolean;
}

/** Only accepted means that the host has durably received the batch. */
export class DeliveryResult {
  private constructor(
    public readonly status: "accepted" | "busy" | "unknown" | "not_accepted",
    public readonly receipt = "",
    public readonly retryAfterSeconds = 0,
  ) {}

  static accepted(receipt = ""): DeliveryResult {
    return new DeliveryResult("accepted", receipt);
  }
  static busy(retryAfterSeconds = 5): DeliveryResult {
    return new DeliveryResult("busy", "", retryAfterSeconds);
  }
  static unknown(): DeliveryResult {
    return new DeliveryResult("unknown");
  }
  /** Resolver-only proof that the previous delivery was not accepted. */
  static notAccepted(): DeliveryResult {
    return new DeliveryResult("not_accepted");
  }
}

export class FeedDelivery implements CallbackContext {
  constructor(
    public readonly batchId: string,
    public readonly sequence: number,
    public readonly agentId: string,
    public readonly feed: Feed,
    public readonly deadlineAt: number,
    public readonly signal: AbortSignal,
  ) {}
  get items(): readonly FeedItem[] {
    return this.feed.items;
  }
  get cancelled(): boolean {
    return this.signal.aborted || Date.now() >= this.deadlineAt;
  }
}

export interface ClientOptions {
  baseUrl: string;
  appCredential: string;
  externalAgentId: string;
  runtimeName: string;
  runtimeVersion: string;
  stateDir: string;
  pushToAgent: (delivery: FeedDelivery) => MaybePromise<DeliveryResult>;
  contextProvider?: (context: CallbackContext) => MaybePromise<ContextInput>;
  deliveryStatus?: (delivery: FeedDelivery) => MaybePromise<DeliveryResult>;
  onStatus?: (state: string, reason: string) => MaybePromise<void>;
  feedPollIntervalSeconds?: number;
  runtimePath?: string;
  autoUpdate?: boolean;
}

type Packet = { type: string; id?: string; data?: unknown; error?: string };
type Waiter = { resolve: () => void; reject: (error: Error) => void; timer: NodeJS.Timeout };
type Job = { controller: AbortController; timer: NodeJS.Timeout };
const MAX_LINE_BYTES = 1 << 20;
const MAX_QUEUED_BYTES = 4 << 20;
const isRecord = (value: unknown): value is Record<string, unknown> =>
  value !== null && typeof value === "object" && !Array.isArray(value);
const integer = (value: unknown): value is number =>
  typeof value === "number" && Number.isSafeInteger(value);

/** Owns one launcher process; construct a new Client to restart after stop. */
export class Client {
  public lastStatus = "not_started";
  public lastReason = "";
  public coreVersion = "";
  readonly #config: Record<string, unknown>;
  private readonly binary: string;
  readonly #options: ClientOptions;
  private process?: ChildProcessWithoutNullStreams;
  private startRequested = false;
  private closed = false;
  private exited = false;
  private stopping = false;
  private ready = false;
  private registered = false;
  private pending = Buffer.alloc(0);
  private readonly decoder = new TextDecoder("utf-8", { fatal: true });
  private readonly jobs = new Map<string, Job>();
  private statusBusy = false;
  private readonly readyWaiters = new Set<Waiter>();
  private readonly registeredWaiters = new Set<Waiter>();
  private readonly closeWaiters = new Set<() => void>();
  private queue: Buffer[] = [];
  private queuedBytes = 0;
  private writing = false;
  private stopPromise?: Promise<void>;
  private cleanupError?: Error;
  private posixGroupRevoked = false;

  constructor(options: ClientOptions) {
    const strings = [options.baseUrl, options.appCredential, options.externalAgentId,
      options.runtimeName, options.runtimeVersion, options.stateDir];
    if (strings.some((value) => typeof value !== "string" || !value) ||
        typeof options.pushToAgent !== "function" ||
        [options.contextProvider, options.deliveryStatus, options.onStatus]
          .some((callback) => callback !== undefined && typeof callback !== "function") ||
        (options.runtimePath !== undefined && (typeof options.runtimePath !== "string" || !options.runtimePath)) ||
        (options.autoUpdate !== undefined && typeof options.autoUpdate !== "boolean") ||
        (options.feedPollIntervalSeconds !== undefined && !integer(options.feedPollIntervalSeconds))) {
      throw new TypeError("invalid SDK client options");
    }
    this.#options = { ...options };
    this.#config = {
      base_url: options.baseUrl,
      app_credential: options.appCredential,
      external_agent_id: options.externalAgentId,
      runtime_name: options.runtimeName,
      runtime_version: options.runtimeVersion,
      state_dir: resolve(options.stateDir),
      feed_poll_interval_seconds: options.feedPollIntervalSeconds ?? 3600,
      context_provider: options.contextProvider !== undefined,
      auto_update: options.autoUpdate ?? true,
    };
    const suffix = process.platform === "win32" ? ".exe" : "";
    this.binary = options.runtimePath ? resolve(options.runtimePath) :
      resolve(__dirname, "../bin/eigenflux-sdk-launcher" + suffix);
  }

  start(): this {
    if (this.startRequested) {
      throw new Error("SDK client already started; create a new client to restart");
    }
    this.startRequested = true;
    try {
      const child = spawn(this.binary, [], {
        stdio: ["pipe", "pipe", "pipe"], windowsHide: true,
        // Never share the host's process group when forced cleanup is needed.
        detached: process.platform !== "win32",
      });
      this.process = child;
      child.on("error", () => this.finish("runtime_start_failed"));
      child.on("close", () => {
        // Direct-child exit can precede its workers. Revoke the owned POSIX
        // group before marking the client exited or resolving stop waiters.
        if (process.platform !== "win32" && child.pid) {
          try { this.forceStopOwnedRuntime(); } catch {
            this.cleanupError = new Error("SDK runtime could not be stopped");
          }
        }
        this.exited = true;
        this.finish(this.stopping ? "" : this.pending.length ? "invalid_runtime_protocol" : "runtime_exited");
        if (this.cleanupError) this.lastReason = "runtime_cleanup_failed";
        for (const complete of [...this.closeWaiters]) complete();
      });
      child.stdin.on("error", () => this.fail("runtime_pipe_closed"));
      child.stdout.on("error", () => this.fail("runtime_pipe_closed"));
      child.stdout.on("data", (chunk: Buffer) => this.read(chunk));
      // Drain stderr without retaining or exposing potentially private text.
      child.stderr.on("data", () => {});
      child.stderr.on("error", () => {});
      if (!this.send({ type: "start", config: this.#config })) this.fail("invalid_start_configuration");
    } catch {
      this.exited = true;
      this.finish("runtime_start_failed");
      throw new Error("SDK runtime could not be started");
    }
    return this;
  }

  /** Inspection and JSON logging must not reveal configuration or callbacks. */
  toJSON(): { lastStatus: string; lastReason: string; coreVersion: string } {
    return { lastStatus: this.lastStatus, lastReason: this.lastReason, coreVersion: this.coreVersion };
  }
  [inspect.custom](): object {
    return this.toJSON();
  }

  waitUntilReady(timeoutMs = 10_000): Promise<void> {
    return this.wait("ready", timeoutMs);
  }
  waitUntilRegistered(timeoutMs = 30_000): Promise<void> {
    return this.wait("registered", timeoutMs);
  }

  /** Resolves on the owned launcher's actual close, including unexpected exit. */
  waitUntilStopped(): Promise<void> {
    if (!this.startRequested) return Promise.reject(new Error("SDK client is not started"));
    if (this.exited) return Promise.resolve();
    return new Promise<void>((resolveStopped) => {
      const complete = (): void => {
        this.closeWaiters.delete(complete);
        resolveStopped();
      };
      this.closeWaiters.add(complete);
    });
  }

  stop(timeoutMs = 15_000): Promise<void> {
    if (this.stopPromise) return this.stopPromise;
    if (this.cleanupError) return Promise.reject(this.cleanupError);
    if (!this.startRequested || this.exited || !this.process) return Promise.resolve();
    if (!Number.isFinite(timeoutMs) || timeoutMs < 0) return Promise.reject(new TypeError("invalid SDK stop timeout"));
    let resolveStop!: () => void;
    let rejectStop!: (error: Error) => void;
    // Abort listeners may synchronously call stop(). Publish the shared promise
    // before cancellation or any other operation that invokes host code.
    this.stopPromise = new Promise<void>((resolve, reject) => {
      resolveStop = resolve;
      rejectStop = reject;
    });
    this.stopping = true;
    let killTimer: NodeJS.Timeout | undefined;
    const complete = (): void => {
      clearTimeout(timer);
      if (killTimer) clearTimeout(killTimer);
      this.closeWaiters.delete(complete);
      if (this.cleanupError) rejectStop(this.cleanupError);
      else resolveStop();
    };
    const timer = setTimeout(() => {
      try { this.forceStopOwnedRuntime(); } catch {
        this.closeWaiters.delete(complete);
        rejectStop(new Error("SDK runtime could not be stopped"));
        return;
      }
      if (!this.exited) {
        killTimer = setTimeout(() => {
          this.closeWaiters.delete(complete);
          rejectStop(new Error("SDK runtime did not stop"));
        }, 5_000);
      }
    }, timeoutMs);
    this.closeWaiters.add(complete);
    this.cancelJobs();
    if (!this.exited && !this.send({ type: "stop" })) {
      try { this.forceStopOwnedRuntime(); } catch {
        clearTimeout(timer);
        this.closeWaiters.delete(complete);
        rejectStop(new Error("SDK runtime could not be stopped"));
      }
    }
    return this.stopPromise;
  }

  private send(message: Record<string, unknown>): boolean {
    if (this.closed || !this.process) return false;
    let bytes: Buffer;
    try {
      const encoded = JSON.stringify(message, (_key, value: unknown) => {
        if (value === undefined || typeof value === "function" || typeof value === "symbol" ||
            typeof value === "bigint" || (typeof value === "number" && !Number.isFinite(value))) {
          throw new TypeError("callback response must contain JSON values");
        }
        return value;
      });
      bytes = Buffer.from(encoded + "\n", "utf8");
    } catch {
      return false;
    }
    if (bytes.length > MAX_LINE_BYTES || this.queuedBytes + bytes.length > MAX_QUEUED_BYTES) return false;
    this.queue.push(bytes);
    this.queuedBytes += bytes.length;
    this.flush();
    return true;
  }

  private flush(): void {
    if (this.writing || this.closed || !this.process) return;
    const bytes = this.queue.shift();
    if (!bytes) {
      if (this.stopping) this.process.stdin.end();
      return;
    }
    this.writing = true;
    try {
      this.process.stdin.write(bytes, (error?: Error | null) => {
        this.queuedBytes -= bytes.length;
        this.writing = false;
        if (error) this.fail("runtime_pipe_closed");
        else this.flush();
      });
    } catch {
      this.writing = false;
      this.fail("runtime_pipe_closed");
    }
  }

  private read(chunk: Buffer): void {
    if (this.closed) return;
    this.pending = Buffer.concat([this.pending, chunk]);
    let newline: number;
    while ((newline = this.pending.indexOf(10)) !== -1) {
      if (newline + 1 > MAX_LINE_BYTES) {
        this.fail("invalid_runtime_protocol");
        return;
      }
      const bytes = this.pending.subarray(0, newline);
      this.pending = this.pending.subarray(newline + 1);
      let value: unknown;
      try {
        value = JSON.parse(this.decoder.decode(bytes));
      } catch {
        this.fail("invalid_runtime_protocol");
        return;
      }
      if (!isRecord(value) || typeof value.type !== "string") {
        this.fail("invalid_runtime_protocol");
        return;
      }
      this.packet(value as Packet);
      if (this.closed) return;
    }
    if (this.pending.length >= MAX_LINE_BYTES) this.fail("invalid_runtime_protocol");
  }

  private packet(message: Packet): void {
    if (message.type === "ready") {
      if (!isRecord(message.data) || typeof message.data.version !== "string") {
        this.fail("invalid_runtime_protocol");
        return;
      }
      this.coreVersion = message.data.version;
      this.ready = true;
      this.resolveWaiters(this.readyWaiters);
    } else if (message.type === "status") {
      if (!isRecord(message.data) || typeof message.data.state !== "string" || typeof message.data.reason !== "string") {
        this.fail("invalid_runtime_protocol");
        return;
      }
      this.lastStatus = message.data.state;
      this.lastReason = message.data.reason;
      if (this.lastStatus === "started") {
        this.registered = true;
        this.resolveWaiters(this.registeredWaiters);
      }
      if (this.#options.onStatus && !this.statusBusy && !this.stopping) {
        this.statusBusy = true;
        const state = this.lastStatus;
        const reason = this.lastReason;
        void Promise.resolve().then(() => this.#options.onStatus!(state, reason))
          .catch(() => {}).finally(() => { this.statusBusy = false; });
      }
    } else if (message.type === "cancel") {
      if (typeof message.id === "string") this.jobs.get(message.id)?.controller.abort();
    } else if (["context.request", "delivery.request", "delivery.status"].includes(message.type)) {
      this.dispatch(message);
    }
  }

  private dispatch(message: Packet): void {
    if (typeof message.id !== "string" || !message.id || message.id.length > 128 ||
        !isRecord(message.data) || !integer(message.data.deadline_at) || this.jobs.has(message.id)) {
      this.fail("invalid_runtime_protocol");
      return;
    }
    if (this.stopping) return;
    if (this.jobs.size >= 2) {
      const response = message.type === "delivery.request"
        ? { type: "response", id: message.id, data: { status: "busy", retry_after_seconds: 5 } }
        : { type: "response", id: message.id, error: "host_busy" };
      if (!this.send(response)) this.fail("runtime_pipe_closed");
      return;
    }
    const controller = new AbortController();
    const deadlineAt = message.data.deadline_at;
    // Runtime deadlines are short. Bound the timer delay without extending the deadline.
    const timer = setTimeout(() => controller.abort(), Math.max(0, Math.min(deadlineAt - Date.now(), 2_147_483_647)));
    timer.unref();
    this.jobs.set(message.id, { controller, timer });
    void this.callback(message, controller, deadlineAt).finally(() => {
      clearTimeout(timer);
      this.jobs.delete(message.id!);
    });
  }

  private async callback(message: Packet, controller: AbortController, deadlineAt: number): Promise<void> {
    let reply: Record<string, unknown> = { type: "response", id: message.id };
    try {
      if (controller.signal.aborted || Date.now() >= deadlineAt) throw new Error();
      if (message.type === "context.request") {
        if (!this.#options.contextProvider) throw new Error();
        const signal = controller.signal;
        const result = await this.#options.contextProvider({
          deadlineAt, signal,
          get cancelled(): boolean { return signal.aborted || Date.now() >= deadlineAt; },
        });
        if (!isRecord(result)) throw new Error();
        const keys = Object.keys(result);
        if (keys.length !== 1) throw new Error();
        if (keys[0] === "summary" && typeof result.summary === "string") reply.data = { summary: result.summary };
        else if (keys[0] === "fields" && isRecord(result.fields)) reply.data = { fields: result.fields };
        else throw new Error();
      } else {
        const data = message.data as Record<string, unknown>;
        if (typeof data.batch_id !== "string" || !data.batch_id || !integer(data.sequence) || data.sequence < 0 ||
            typeof data.agent_id !== "string" || !data.agent_id || !isRecord(data.feed) ||
            !Array.isArray(data.feed.items) || !data.feed.items.every(isRecord)) throw new Error();
        const delivery = new FeedDelivery(data.batch_id, data.sequence, data.agent_id, data.feed as Feed,
          deadlineAt, controller.signal);
        const callback = message.type === "delivery.request" ? this.#options.pushToAgent : this.#options.deliveryStatus;
        const outcome = callback ? await callback(delivery) : DeliveryResult.unknown();
        if (!(outcome instanceof DeliveryResult) ||
            !["accepted", "busy", "unknown", "not_accepted"].includes(outcome.status) ||
            (message.type === "delivery.request" && outcome.status === "not_accepted") ||
            (message.type === "delivery.status" && outcome.status === "busy") ||
            typeof outcome.receipt !== "string" || Buffer.byteLength(outcome.receipt) > 1024 ||
            !integer(outcome.retryAfterSeconds)) throw new Error();
        reply.data = { status: outcome.status, receipt: outcome.receipt, retry_after_seconds: outcome.retryAfterSeconds };
      }
    } catch {
      // Host exceptions can contain credentials and private context.
      reply = { type: "response", id: message.id, error: "host_callback_failed" };
    }
    if (!this.closed && !this.stopping && !this.send(reply)) {
      if (!this.send({ type: "response", id: message.id, error: "invalid_callback_response" })) {
        this.fail("runtime_pipe_closed");
      }
    }
  }

  private wait(kind: "ready" | "registered", timeoutMs: number): Promise<void> {
    if (!Number.isFinite(timeoutMs) || timeoutMs < 0) return Promise.reject(new TypeError("invalid SDK wait timeout"));
    if (this.closed || this.stopping) return Promise.reject(new Error("SDK runtime exited; inspect lastStatus and configuration"));
    if (kind === "ready" ? this.ready : this.registered) return Promise.resolve();
    const waiters = kind === "ready" ? this.readyWaiters : this.registeredWaiters;
    return new Promise<void>((resolveWait, rejectWait) => {
      const waiter: Waiter = {
        resolve: resolveWait, reject: rejectWait,
        timer: setTimeout(() => {
          waiters.delete(waiter);
          if (kind === "ready") this.fail("runtime_ready_timeout");
          rejectWait(new Error("SDK runtime did not become ready in time"));
        }, timeoutMs),
      };
      waiters.add(waiter);
    });
  }

  private resolveWaiters(waiters: Set<Waiter>): void {
    for (const waiter of waiters) { clearTimeout(waiter.timer); waiter.resolve(); }
    waiters.clear();
  }
  private cancelJobs(): void {
    for (const job of this.jobs.values()) { clearTimeout(job.timer); job.controller.abort(); }
  }
  private fail(reason: string): void {
    this.finish(reason);
    this.process?.stdin.destroy();
    this.process?.stdout.destroy();
    this.process?.stderr.destroy();
    try { this.forceStopOwnedRuntime(); } catch { this.lastReason = "runtime_cleanup_failed"; }
  }
  private forceStopOwnedRuntime(): void {
    const child = this.process;
    if (!child || this.exited || this.posixGroupRevoked) return;
    try {
      if (process.platform !== "win32" && child.pid) {
        // The detached launcher's group contains only its own Go workers.
        process.kill(-child.pid, "SIGKILL");
      } else {
        // On Windows the launcher owns a kill-on-close Job Object.
        child.kill("SIGKILL");
      }
    } catch (error) {
      if ((error as NodeJS.ErrnoException).code !== "ESRCH") {
        throw new Error("SDK runtime could not be stopped");
      }
    }
    // A successful kill (or absent group) needs no second signal on close.
    // Darwin can return EPERM while only exiting members remain in that group.
    if (process.platform !== "win32" && child.pid) this.posixGroupRevoked = true;
  }
  private finish(reason: string): void {
    if (this.closed) return;
    this.closed = true;
    this.pending = Buffer.alloc(0);
    this.queue = [];
    this.queuedBytes = 0;
    this.cancelJobs();
    this.lastStatus = "stopped";
    this.lastReason = this.stopping ? "" : reason;
    for (const waiters of [this.readyWaiters, this.registeredWaiters]) {
      for (const waiter of waiters) {
        clearTimeout(waiter.timer);
        waiter.reject(new Error("SDK runtime exited; inspect lastStatus and configuration"));
      }
      waiters.clear();
    }
  }
}
