import { z } from "./vendor/zod.mjs";

const integer = z.number().int();
const timestamp = z.iso.datetime({ offset: true });
const nonnegative = z.number().nonnegative();
export const schedulingModeSchema = z.literal(["fixed", "adaptive"]);
const hostSchema = z.object({
  sampledAt: nonnegative, totalMemoryBytes: integer.positive(), availableMemoryBytes: integer.nonnegative(),
  cpuCores: integer.positive(), cpuBusyCores: nonnegative,
  memoryPressure: z.literal(["normal", "warning", "critical"]), swapUsedBytes: integer.nonnegative(),
  swapInBytesPerSecond: nonnegative, swapOutBytesPerSecond: nonnegative,
  diskFreeBytes: integer.nonnegative(), machine: z.string(), complete: z.boolean().optional(),
});
export const predictionSchema = z.object({
  memoryBytes: integer.nonnegative(), cpuCores: nonnegative, durationSeconds: nonnegative.nullable(),
  samples: integer.nonnegative(), confidence: z.literal(["unknown", "low", "medium", "high"]),
  source: z.literal(["variant", "family", "prior"]), familySamples: integer.nonnegative().optional(),
});
const identitySchema = z.string().regex(/^[0-9a-f]{64}$/);
const labelSchema = z.string().min(1).max(120);
const operationSchema = z.literal(["tests", "browser-tests", "native-tests", "race-tests", "full-tests", "build", "lint", "typecheck", "dependencies", "benchmark", "checks", "other"]);
const featureSchema = z.string().regex(/^(flag:-{1,2}[A-Za-z0-9][A-Za-z0-9-]{0,39}|scope:(all|subset)|script:[A-Za-z0-9:_.-]{1,40}|cache:(cold|warm))$/);
const featuresSchema = z.array(featureSchema).max(32);
const resourcesSchema = z.object({
  prediction: predictionSchema,
  learning: z.object({
    id: identitySchema, label: labelSchema, reason: z.string().max(4096),
    // The job's own learned operation and parameters; absent from controllers that predate them.
    operation: operationSchema.optional(), features: featuresSchema.optional(),
  }).optional(),
  observed: z.object({
    memoryBytes: integer.nonnegative(), peakMemoryBytes: integer.nonnegative(), cpuSeconds: nonnegative,
    cpuCores: nonnegative, durationSeconds: nonnegative, samples: integer.nonnegative(), complete: z.boolean(),
  }).nullable(),
  decision: z.object({ allowed: z.boolean(), reason: z.string() }).nullable(),
});
const laneNameSchema = z.string().regex(/^[a-z][a-z0-9-]{0,31}$/);
// The vendored zod subset has no record type; a catchall object checks the same.
const leaseMetaSchema = z.object({}).catchall(z.string().max(512)).refine((meta) =>
  Object.keys(meta).length <= 8 && Object.keys(meta).every((key) => /^[a-z][a-z0-9_]{0,31}$/.test(key)));
// Lane and lease fields are optional: daemons that predate plugin lanes omit them.
export const jobSchema = z.object({
  id: integer.nonnegative(), state: z.string().min(1), title: z.string(),
  project: z.string(), branch: z.string(), directory: z.string(),
  executable: z.string(), priority: integer, queuePosition: integer.positive().nullable(),
  submittedAt: timestamp.nullable(), startedAt: timestamp.nullable(),
  finishedAt: timestamp.nullable(), exitCode: integer.nullable(),
  logPath: z.string(), canReorder: z.boolean(), canStart: z.boolean(),
  canCancel: z.boolean(), phase: z.string(),
  resources: resourcesSchema.optional(),
  lane: laneNameSchema.optional(), kind: z.literal(["command", "lease"]).optional(),
  label: z.string().max(120).optional(),
  meta: leaseMetaSchema.optional(),
  ownerPid: integer.positive().nullable().optional(), ownerAlive: z.boolean().nullable().optional(),
  position: integer.positive().nullable().optional(), queuedAt: timestamp.nullable().optional(),
  grantedAt: timestamp.nullable().optional(), renewedAt: timestamp.nullable().optional(),
  expiresAt: timestamp.nullable().optional(), reason: z.string().max(64).nullable().optional(),
});
export const laneSchema = z.object({
  name: laneNameSchema, label: z.string().min(1).max(40), plugin: laneNameSchema.nullable(),
  concurrency: integer.min(1).max(8), priority: integer.min(-100).max(100), sharesLimit: z.boolean(),
  running: integer.nonnegative(), held: integer.nonnegative(), waiting: integer.nonnegative(),
  removed: z.boolean().optional(),
});
export const pluginSchema = z.object({
  name: z.string().min(1).max(64), loaded: z.boolean(), error: z.string().max(4096).nullable(),
  warning: z.string().max(4096).nullable().optional(), lanes: z.array(laneNameSchema).max(8),
});
const hogSchema = z.object({
  category: z.literal(["containers", "simulators", "agents", "browsers", "ides", "other", "queue"]),
  cpuCores: nonnegative, memoryBytes: integer.nonnegative(), name: z.string().min(1).max(255),
  processes: integer.positive(), suggestion: z.string().max(256).optional(),
});
export const snapshotSchema = z.object({
  updatedAt: timestamp,
  queue: z.object({
    status: z.string().min(1), limit: integer.min(1).max(8),
    running: integer.nonnegative(), waiting: integer.nonnegative(), legacyOccupied: z.boolean(),
    // Absent from older daemons: a pause the daemon took after an unclean restart.
    pausedByRestart: z.boolean().optional(),
    // Set only while a drain closes intake, or when its file cannot be trusted.
    drainUntil: z.string().max(64).optional(), drainError: z.string().max(4096).optional(),
  }),
  jobs: z.array(jobSchema).max(10000),
  scheduler: z.object({
    mode: schedulingModeSchema, available: z.boolean(), reason: z.string(),
    updatedAt: timestamp.nullable(), host: hostSchema.nullable(), hogs: z.array(hogSchema).max(8).optional(),
    // Absent from controllers that predate the swap brake.
    brake: z.object({ engaged: z.boolean(), reason: z.string() }).nullable().optional(),
    floorOverHeadroom: z.boolean().optional(),
    overHeadroom: z.literal(["memory", "cpu", "both"]).optional(),
  }).optional(),
  lanes: z.array(laneSchema).max(512).optional(),
  plugins: z.array(pluginSchema).max(64).optional(),
}).refine((snapshot) => new Set(snapshot.jobs.map((job) => job.id)).size === snapshot.jobs.length);
export const csrfSchema = z.object({ token: z.string().min(1).max(4096) });
export const resultSchema = z.object({ ok: z.literal(true) });
export const errorSchema = z.object({ error: z.string().min(1).max(4096) });
export const logSchema = z.object({ output: z.string().max(262144), truncated: z.boolean() });
export const waiting = (job) => ["queued", "waiting", "stashed"].includes(job.state);
export const running = (job) => ["running", "starting", "cancelling", "paused", "held"].includes(job.state);
// Whether a waiting job already heads ("next") or ends ("last") its lane, so moving it changes nothing.
// Order is the daemon's: priority descending, then job ID, among the lane's waiting items.
export function atLaneEnd(job, jobs, action) {
  if (!waiting(job) || (action !== "next" && action !== "last")) return false;
  const ahead = (other, subject) => other.priority > subject.priority || (other.priority === subject.priority && other.id < subject.id);
  const peers = jobs.filter((other) => other.id !== job.id && waiting(other) && (other.lane ?? "default") === (job.lane ?? "default"));
  return !peers.some((other) => (action === "next" ? ahead(other, job) : ahead(job, other)));
}

export function eligible(job, action) {
  if (!job) return false;
  if (action === "start") return job.canStart && waiting(job);
  if (action === "next" || action === "last") return job.canReorder && waiting(job);
  return action === "cancel" && job.canCancel;
}

const significanceSchema = z.object({
  feature: featureSchema, significant: z.boolean(), oneWorkload: z.boolean(), pinned: z.literal(["significant", "ignored"]).nullable(),
  differences: z.array(z.object({ metric: z.literal(["memory", "cpu", "duration"]), ratio: z.number().positive(),
    runs: integer.nonnegative(), median: z.number().nonnegative(), otherRuns: integer.nonnegative(), otherMedian: z.number().nonnegative() })).max(3),
});
const profileSchema = z.object({
  id: identitySchema, label: labelSchema, memberCount: integer.nonnegative(), variantCount: integer.nonnegative(),
  successCount: integer.nonnegative(), incompleteCount: integer.nonnegative(), peakMemoryBytes: integer.nonnegative(),
  peakCpuCores: nonnegative, lastRunAt: nonnegative.nullable(), memoryFloorBytes: integer.positive().max(2 ** 50).nullable(),
  cpuFloorCores: z.number().positive().max(1024).nullable(),
  // Absent from daemons that predate project grouping.
  project: z.string().min(1).max(120).optional(), operation: operationSchema.optional(), tool: z.string().max(32).optional(),
  confidence: z.literal(["unknown", "low", "medium", "high"]).optional(), significantFeatures: z.array(featureSchema).max(256).optional(),
});
const controllerFields = {
  controllerAppliedRevision: integer.nonnegative().nullable(), controllerStatus: z.string().max(4096),
};
export const profileCatalogSchema = z.object({
  revision: integer.nonnegative(), profiles: z.array(profileSchema).max(100), total: integer.nonnegative(),
  offset: integer.nonnegative(), limit: integer.min(1).max(100), ...controllerFields,
  projects: z.array(z.string().min(1).max(120)).max(500).optional(),
});
export const profileDetailSchema = z.object({
  revision: integer.nonnegative(), profile: profileSchema, ...controllerFields,
  members: z.array(z.object({ family: identitySchema, label: labelSchema, project: z.string().max(120), executable: z.string().max(120),
    features: featuresSchema.optional(), operation: operationSchema.optional(), tool: z.string().max(32).optional(),
    measurements: z.object({ variantCount: integer.nonnegative(), successCount: integer.nonnegative(), incompleteCount: integer.nonnegative(),
      peakMemoryBytes: integer.nonnegative(), peakCpuCores: nonnegative, lastRunAt: nonnegative.nullable() }).optional(),
  })).max(256),
  memberPage: z.object({ total: integer.nonnegative(), offset: integer.nonnegative(), limit: integer.min(1).max(256), query: z.string().max(120) }).optional(),
  inspectedFamily: identitySchema.optional(),
  variants: z.array(z.object({ id: identitySchema, family: identitySchema, successCount: integer.nonnegative(),
    incompleteCount: integer.nonnegative(), lastRunAt: nonnegative.nullable(), peakMemoryBytes: integer.nonnegative(), peakCpuCores: nonnegative })).max(256),
  runs: z.array(z.object({ id: z.string().min(1).max(128), family: identitySchema, variant: identitySchema, machine: identitySchema,
    sampledAt: nonnegative, memoryBytes: integer.nonnegative(), cpuCores: nonnegative, cpuSeconds: nonnegative,
    durationSeconds: nonnegative, success: z.boolean(), features: featuresSchema.optional() })).max(100),
  prediction: predictionSchema.nullable(), predictionMachine: identitySchema.nullable(),
  significance: z.array(significanceSchema).max(256).optional(),
  truncated: z.object({ members: z.boolean(), variants: z.boolean(), runs: z.boolean() }),
});
const headroomSchema = integer.min(5).max(50);
// `agent-heavy settings get`: the headroom, in percent.
export const settingsSchema = z.object({ "headroom.cpu": headroomSchema, "headroom.memory": headroomSchema });
// `agent-heavy advice --json`.
export const adviceSchema = z.object({
  action: z.literal(["raise", "lower", "keep"]), limit: integer.min(1).max(8).nullable(),
  otherAppsPressure: z.boolean(), reason: z.string().max(4096),
  signals: z.object({
    finishedJobs: integer.nonnegative(), fullShare: nonnegative.max(1), kills: integer.nonnegative(),
    minutesAtLimit: integer.nonnegative(), otherPressureShare: nonnegative.max(1),
    queueKills: integer.nonnegative(), queuePressureShare: nonnegative.max(1), waitSeconds: nonnegative,
  }),
});
// The regroup preview or result the CLI prints; the dashboard does not call it yet.
export const profileRegroupSchema = z.object({
  revision: integer.nonnegative(), profilesBefore: integer.nonnegative(), profilesAfter: integer.nonnegative(),
  familiesGrouped: integer.nonnegative(), applied: z.boolean(),
  groups: z.array(z.object({ id: identitySchema, label: labelSchema, memberCount: integer.positive(),
    successCount: integer.nonnegative(), incompleteCount: integer.nonnegative() })),
});
