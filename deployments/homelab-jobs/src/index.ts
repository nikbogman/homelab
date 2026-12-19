// homelab-jobs: apps enqueue Jobs for a Stack, a runner on compute claims and runs them,
// and gateway on hub holds a WebSocket here to Wake compute while any are
// pending. Every connection starts from the caller: nothing here calls out.
import { DurableObject, WorkerEntrypoint } from "cloudflare:workers";
import { LEASE_MS, MAX_ATTEMPTS } from "./limits";

export interface Env {
  JOBS: DurableObjectNamespace<Jobs>;
  GATEWAY_TOKEN: string;
  APP_TOKENS: string; // JSON {app: token}
  STACK_TOKENS: string; // JSON {stack: token}
}

export type Status = "queued" | "running" | "done" | "dead";

export interface Job {
  id: string;
  stack: string;
  type: string;
  status: Status;
  attempts: number;
  payload: unknown;
  result?: unknown;
  error?: string;
  created_at: number;
}

const KEEP_MS = 7 * 24 * 3600_000; // done and dead Jobs, for apps to read
const ALARM_MS = 30_000;
const MAX_BYTES = 64 * 1024;
const LABEL = /^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$/;

// Error classes don't survive DO RPC, so the message carries the 400.
const BAD = "bad request: ";
class BadRequest extends Error {
  constructor(msg: string) {
    super(BAD + msg);
  }
}

function json(data: string, what: string): string {
  if (data.length > MAX_BYTES) throw new BadRequest(`${what} is over 64 KB`);
  return data;
}

// One instance holds every Job: one table, and one place to broadcast from.
// ponytail: single DO; one per Stack (idFromName(stack)) if it ever gets busy.
export class Jobs extends DurableObject<Env> {
  sql = this.ctx.storage.sql;

  constructor(ctx: DurableObjectState, env: Env) {
    super(ctx, env);
    this.sql.exec(`CREATE TABLE IF NOT EXISTS jobs (
      id TEXT PRIMARY KEY, stack TEXT NOT NULL, type TEXT NOT NULL,
      payload TEXT NOT NULL, status TEXT NOT NULL, attempts INTEGER NOT NULL DEFAULT 0,
      lease_until INTEGER, result TEXT, error TEXT,
      created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL)`);
    this.sql.exec(`CREATE INDEX IF NOT EXISTS jobs_queue ON jobs (stack, status, created_at)`);
    // gateway's keepalive, answered without waking a hibernated DO.
    ctx.setWebSocketAutoResponse(new WebSocketRequestResponsePair("ping", "pong"));
  }

  enqueue(stack: string, type: string, payload: unknown): { id: string } {
    if (!LABEL.test(stack)) throw new BadRequest("stack must be a lowercase DNS label");
    if (typeof type !== "string" || !type) throw new BadRequest("type is required");
    const id = crypto.randomUUID();
    const now = Date.now();
    this.sql.exec(
      `INSERT INTO jobs (id, stack, type, payload, status, created_at, updated_at) VALUES (?, ?, ?, ?, 'queued', ?, ?)`,
      id, stack, type, json(JSON.stringify(payload ?? null), "payload"), now, now,
    );
    this.broadcast();
    return { id };
  }

  get(id: string): Job | null {
    const row = this.sql.exec(`SELECT * FROM jobs WHERE id = ?`, id).toArray()[0];
    return row ? view(row) : null;
  }

  // Oldest queued Job of the stack, now leased to the caller.
  async claim(stack: string): Promise<Job | null> {
    const now = Date.now();
    const row = this.sql.exec(
      `UPDATE jobs SET status = 'running', attempts = attempts + 1, lease_until = ?, updated_at = ?
       WHERE id = (SELECT id FROM jobs WHERE stack = ? AND status = 'queued' ORDER BY created_at LIMIT 1)
       RETURNING *`,
      now + LEASE_MS, now, stack,
    ).toArray()[0];
    if (!row) return null;
    await this.ensureAlarm();
    this.broadcast();
    return view(row);
  }

  heartbeat(stack: string, id: string): boolean {
    const now = Date.now();
    return this.sql.exec(
      `UPDATE jobs SET lease_until = ?, updated_at = ? WHERE id = ? AND stack = ? AND status = 'running' RETURNING id`,
      now + LEASE_MS, now, id, stack,
    ).toArray().length > 0;
  }

  done(stack: string, id: string, result: unknown): boolean {
    const ok = this.sql.exec(
      `UPDATE jobs SET status = 'done', result = ?, error = NULL, lease_until = NULL, updated_at = ?
       WHERE id = ? AND stack = ? AND status = 'running' RETURNING id`,
      json(JSON.stringify(result ?? null), "result"), Date.now(), id, stack,
    ).toArray().length > 0;
    if (ok) this.broadcast();
    return ok;
  }

  // A failed attempt goes back in the queue until it has had MAX_ATTEMPTS.
  fail(stack: string, id: string, error: string): boolean {
    const ok = this.sql.exec(
      `UPDATE jobs SET status = CASE WHEN attempts >= ? THEN 'dead' ELSE 'queued' END,
         error = ?, lease_until = NULL, updated_at = ?
       WHERE id = ? AND stack = ? AND status = 'running' RETURNING id`,
      MAX_ATTEMPTS, String(error).slice(0, 4096), Date.now(), id, stack,
    ).toArray().length > 0;
    if (ok) this.broadcast();
    return ok;
  }

  // Queued + running Jobs per stack. Running counts, so gateway doesn't
  // Suspend compute under a Job.
  pending(): Record<string, number> {
    const out: Record<string, number> = {};
    for (const r of this.sql.exec(
      `SELECT stack, COUNT(*) AS n FROM jobs WHERE status IN ('queued', 'running') GROUP BY stack`,
    )) out[r.stack as string] = r.n as number;
    return out;
  }

  // Expired leases go back to the queue (or die), and old results go.
  async alarm() {
    const now = Date.now();
    const expired = this.sql.exec(
      `UPDATE jobs SET status = CASE WHEN attempts >= ? THEN 'dead' ELSE 'queued' END,
         error = 'lease expired', lease_until = NULL, updated_at = ?
       WHERE status = 'running' AND lease_until < ? RETURNING id`,
      MAX_ATTEMPTS, now, now,
    ).toArray().length;
    this.sql.exec(`DELETE FROM jobs WHERE status IN ('done', 'dead') AND updated_at < ?`, now - KEEP_MS);
    if (expired) this.broadcast();
    await this.ensureAlarm();
  }

  private async ensureAlarm() {
    const running = this.sql.exec(`SELECT 1 FROM jobs WHERE status = 'running' LIMIT 1`).toArray().length;
    if (running && (await this.ctx.storage.getAlarm()) == null) {
      await this.ctx.storage.setAlarm(Date.now() + ALARM_MS);
    }
  }

  // gateway's WebSocket: a snapshot now, then one on every change.
  async fetch(_req: Request): Promise<Response> {
    const [client, server] = Object.values(new WebSocketPair());
    this.ctx.acceptWebSocket(server);
    server.send(JSON.stringify({ pending: this.pending() }));
    return new Response(null, { status: 101, webSocket: client });
  }

  private broadcast() {
    const msg = JSON.stringify({ pending: this.pending() });
    for (const ws of this.ctx.getWebSockets()) {
      try {
        ws.send(msg);
      } catch {
        // closed under us; gateway reconnects and gets a snapshot
      }
    }
  }

  webSocketMessage() {}
}

function view(r: Record<string, SqlStorageValue>): Job {
  const j: Job = {
    id: r.id as string,
    stack: r.stack as string,
    type: r.type as string,
    status: r.status as Status,
    attempts: r.attempts as number,
    payload: JSON.parse(r.payload as string),
    created_at: r.created_at as number,
  };
  if (r.result != null) j.result = JSON.parse(r.result as string);
  if (r.error != null) j.error = r.error as string;
  return j;
}

// Constant-time token lookup: the name the token belongs to, or null.
function who(req: Request, tokens: string): string | null {
  const got = new TextEncoder().encode(req.headers.get("Authorization")?.replace(/^Bearer /, "") ?? "");
  let found: string | null = null;
  for (const [name, token] of Object.entries(JSON.parse(tokens || "{}") as Record<string, string>)) {
    const want = new TextEncoder().encode(token);
    if (want.length === got.length && crypto.subtle.timingSafeEqual(want, got)) found = name;
  }
  return found;
}

const unauthorized = () => new Response("unauthorized", { status: 401 });

// Apps on Cloudflare call enqueue/get over a service binding (no token);
// everything else uses fetch with a bearer.
export default class HomelabJobs extends WorkerEntrypoint<Env> {
  private jobs() {
    return this.env.JOBS.get(this.env.JOBS.idFromName("jobs"));
  }

  enqueue(stack: string, type: string, payload: unknown) {
    return this.jobs().enqueue(stack, type, payload);
  }

  get(id: string) {
    return this.jobs().get(id);
  }

  async fetch(req: Request): Promise<Response> {
    try {
      return await this.route(req);
    } catch (e) {
      if ((e as Error)?.message?.startsWith(BAD) || e instanceof SyntaxError) {
        return new Response((e as Error).message, { status: 400 });
      }
      throw e;
    }
  }

  private async route(req: Request): Promise<Response> {
    const { pathname } = new URL(req.url);
    const jobs = this.jobs();
    const m = pathname.match(/^\/jobs\/([^/]+)(?:\/(heartbeat|done|fail))?$/);

    if (pathname === "/gateway" || pathname === "/pending") {
      if (who(req, JSON.stringify({ gateway: this.env.GATEWAY_TOKEN })) == null) return unauthorized();
      if (pathname === "/pending") return Response.json({ pending: await jobs.pending() });
      if (req.headers.get("Upgrade") !== "websocket") return new Response("expected a WebSocket", { status: 426 });
      return jobs.fetch(req);
    }

    // Apps
    if (req.method === "POST" && pathname === "/jobs") {
      if (who(req, this.env.APP_TOKENS) == null) return unauthorized();
      const b = (await req.json()) as { stack: string; type: string; payload: unknown };
      return Response.json(await jobs.enqueue(b.stack, b.type, b.payload), { status: 202 });
    }
    if (req.method === "GET" && m && !m[2]) {
      if (who(req, this.env.APP_TOKENS) == null) return unauthorized();
      const job = await jobs.get(m[1]);
      return job ? Response.json(job) : new Response("not found", { status: 404 });
    }

    // runner: the token says which stack it is.
    const stack = who(req, this.env.STACK_TOKENS);
    if (req.method === "POST" && (pathname === "/claim" || m?.[2])) {
      if (stack == null) return unauthorized();
      if (pathname === "/claim") {
        const job = await jobs.claim(stack);
        return job ? Response.json({ ...(job as Job), lease_ms: LEASE_MS }) : new Response(null, { status: 204 });
      }
      const id = m![1];
      let ok: boolean;
      if (m![2] === "heartbeat") ok = await jobs.heartbeat(stack, id);
      else if (m![2] === "done") ok = await jobs.done(stack, id, ((await req.json()) as { result: unknown }).result);
      else ok = await jobs.fail(stack, id, ((await req.json()) as { error: string }).error);
      // 409: the lease is gone (expired, or another attempt took it).
      return ok ? new Response(null, { status: 204 }) : new Response("not running", { status: 409 });
    }
    return new Response("not found", { status: 404 });
  }
}
