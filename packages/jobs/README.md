# @homelab/jobs

Enqueue Jobs for a Stack on compute and read their results. See [homelab-jobs](../../deployments/homelab-jobs/) for the service and [runner](../../cmd/runner/) for the Stack side.

```ts
import { createJobs, defineJob } from "@homelab/jobs";

export const scrape = defineJob<{ reelId: string }, { title: string }>("unreel", "scrape");

// In a Worker, with a service binding: "services": [{ "binding": "JOBS", "service": "homelab-jobs" }]
const jobs = createJobs(env.JOBS);
// Anywhere else: createJobs({ url: "https://homelab-jobs.<account>.workers.dev", token })

const { id } = await jobs.enqueue(scrape, { reelId });
const result = await jobs.wait(scrape, id); // or jobs.get(scrape, id)
```

Install: `pnpm add "github:nikbogman/homelab#vX.Y.Z&path:packages/jobs"`. npm can't install from a subfolder; with npm, copy `index.ts`.
