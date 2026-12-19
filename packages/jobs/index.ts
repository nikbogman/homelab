// @homelab/jobs: enqueue Jobs for a Stack on compute and read their results, from
// a Worker (service binding to homelab-jobs, no token) or anywhere else (HTTPS
// with an app token). Shipped as TypeScript source; bundlers take it as is.

export type Status = "queued" | "running" | "done" | "dead";

export interface Job<P = unknown, R = unknown> {
  id: string;
  stack: string;
  type: string;
  status: Status;
  attempts: number;
  payload: P;
  result?: R;
  error?: string;
  created_at: number;
}

// A Job type, shared by the app and (as docs) the Stack's worker. P and R
// only type the calls: nothing checks them at run time.
export interface JobDef<P, R> {
  stack: string;
  type: string;
  _types?: [P, R];
}

export function defineJob<P, R>(stack: string, type: string): JobDef<P, R> {
  return { stack, type };
}

// What a service binding to homelab-jobs exposes (its WorkerEntrypoint).
export interface JobsBinding {
  enqueue(stack: string, type: string, payload: unknown): Promise<{ id: string }>;
  get(id: string): Promise<Job | null>;
}

export interface Jobs {
  enqueue<P, R>(def: JobDef<P, R>, payload: P): Promise<{ id: string }>;
  get<P, R>(def: JobDef<P, R>, id: string): Promise<Job<P, R> | null>;
  // Polls until the Job is done (its result) or dead (throws).
  wait<P, R>(def: JobDef<P, R>, id: string, opts?: { every?: number; timeout?: number }): Promise<R>;
}

export function createJobs(via: JobsBinding | { url: string; token: string }): Jobs {
  const api: JobsBinding = "enqueue" in via ? via : http(via.url.replace(/\/$/, ""), via.token);
  const jobs: Jobs = {
    enqueue: (def, payload) => api.enqueue(def.stack, def.type, payload),
    get: async (def, id) => (await api.get(id)) as Job<any, any> | null,
    async wait(def, id, { every = 2000, timeout = 10 * 60_000 } = {}) {
      const end = Date.now() + timeout;
      for (;;) {
        const job = await jobs.get(def, id);
        if (!job) throw new Error(`homelab-jobs: Job ${id} not found`);
        if (job.status === "done") return job.result as any;
        if (job.status === "dead") throw new Error(`homelab-jobs: Job ${id} failed: ${job.error}`);
        if (Date.now() > end) throw new Error(`homelab-jobs: Job ${id} still ${job.status} after ${timeout}ms`);
        await new Promise((r) => setTimeout(r, every));
      }
    },
  };
  return jobs;
}

function http(url: string, token: string): JobsBinding {
  const call = async (path: string, init?: RequestInit) => {
    const res = await fetch(url + path, {
      ...init,
      headers: { Authorization: `Bearer ${token}`, "Content-Type": "application/json" },
    });
    if (res.status === 404 && path.startsWith("/jobs/")) return null;
    if (!res.ok) throw new Error(`homelab-jobs ${path}: ${res.status} ${await res.text()}`);
    return res.json();
  };
  return {
    enqueue: (stack, type, payload) => call("/jobs", { method: "POST", body: JSON.stringify({ stack, type, payload }) }),
    get: (id) => call(`/jobs/${encodeURIComponent(id)}`),
  };
}
