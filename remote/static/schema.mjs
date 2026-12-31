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
const labelSchema = z.string().min(1);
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
// The words, tones and action states the controller computes; the dashboard renders them as they are.
const toneSchema = z.literal(["neutral", "positive", "caution", "critical"]);
const actionBase = z.object({
  visible: z.boolean(), enabled: z.boolean(), reason: z.string().max(4096).optional(),
  confirm: z.object({ action: z.string().min(1), body: z.string().min(1), decline: z.string().min(1), title: z.string().min(1) }).optional(),
});
// A refused action always says why.
const refused = (action) => action.enabled || Boolean(action.reason);
const actionSchema = actionBase.refine(refused);
const jobActionsSchema = z.object({ cancel: actionSchema, last: actionSchema, next: actionSchema, openLog: actionSchema, pause: actionSchema, resume: actionSchema, start: actionSchema });
const choicesSchema = (value) => z.array(z.object({ enabled: z.boolean(), label: z.string().min(1), value })).min(1).max(16);
const choiceActionSchema = (value) => actionBase.extend({ choices: choicesSchema(value) }).refine(refused);
// Lane and lease fields are optional: daemons that predate plugin lanes omit them.
export const jobSchema = z.object({
  id: integer.nonnegative(), state: z.string().min(1), title: z.string(),
  project: z.string(), branch: z.string(), directory: z.string(),
  // In the controller's status only: phone access removes it.
  command: z.string().optional(),
  executable: z.string(), priority: integer, queuePosition: integer.positive().nullable(),
  submittedAt: timestamp.nullable(), startedAt: timestamp.nullable(),
  finishedAt: timestamp.nullable(), exitCode: integer.nullable(),
  logPath: z.string(), phase: z.string(), phaseText: z.string(),
  tags: z.array(z.object({ accent: z.boolean(), text: z.string().min(1) })).max(64),
  waitDetail: z.string(), waitInline: z.boolean(),
  // Go's answer to whether the job is its command's own failure (a kill or a stop is not one).
  countsAsFailure: z.boolean(),
  // Go's rules for the row's detail line: the elapsed time's tone, and whether the line names the status.
  elapsedTone: toneSchema, statusInLine: z.boolean(),
  statusWord: z.string().min(1), tone: toneSchema, icon: z.literal(["running", "paused", "waiting", "failed", "succeeded", "stopped"]),
  list: z.literal(["running", "waiting", "finished"]),
  actions: jobActionsSchema,
  resources: resourcesSchema.optional(),
  lane: laneNameSchema.optional(), kind: z.literal(["command", "lease"]).optional(),
  label: z.string().optional(),
  meta: leaseMetaSchema.optional(),
  ownerPid: integer.positive().nullable().optional(), ownerAlive: z.boolean().nullable().optional(),
  position: integer.positive().nullable().optional(), queuedAt: timestamp.nullable().optional(),
  grantedAt: timestamp.nullable().optional(), renewedAt: timestamp.nullable().optional(),
  expiresAt: timestamp.nullable().optional(), reason: z.string().max(64).nullable().optional(),
// Start and Cancel carry their confirmation on every unfinished job, so a sheet opened on it keeps its words.
}).refine((job) => job.list === "finished" || Boolean(job.actions.cancel.confirm && job.actions.start.confirm));
export const laneSchema = z.object({
  name: laneNameSchema, label: z.string().min(1).max(40), plugin: laneNameSchema.nullable(),
  concurrency: integer.min(1), priority: integer.min(-100).max(100), sharesLimit: z.boolean(),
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
export const queueActionsSchema = z.object({
  drain: actionBase.extend({ choices: choicesSchema(integer), effect: z.string().min(1) }).refine(refused), limit: choiceActionSchema(integer),
  resume: actionSchema, scheduling: choiceActionSchema(schedulingModeSchema), undrain: actionSchema,
});
export const snapshotSchema = z.object({
  updatedAt: timestamp,
  queue: z.object({
    status: z.string().min(1), limit: integer.min(1),
    statusWord: z.string().min(1), tone: toneSchema, mark: z.literal(["idle", "running", "paused", "draining", "attention"]),
    activeText: z.string().min(1), pausedText: z.string().optional(), recentFailures: integer.nonnegative(),
    actions: queueActionsSchema,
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
    headroom: z.object({ cpuLabel: z.string().min(1), cpuShare: nonnegative, memoryLabel: z.string().min(1), memoryShare: nonnegative }).optional(),
    brakeState: z.object({ detail: z.string(), tone: toneSchema, word: z.string().min(1) }),
    pressure: z.object({ tone: toneSchema, word: z.string().min(1) }).optional(),
    notes: z.array(z.object({ detail: z.string(), text: z.string().min(1) })).max(8),
    overHeadroomText: z.string().max(4096).optional(),
    overHeadroomValues: z.object({ cpuIdleShare: z.number(), memoryFreeBytes: integer.nonnegative(), memoryFreeShare: z.number() }).optional(), summary: z.string().min(1).max(256),
  // The over-headroom template and its numbers come together; a measured host has its pressure word.
  }).refine((scheduler) => (scheduler.overHeadroomText === undefined) === (scheduler.overHeadroomValues === undefined) && (!scheduler.host || Boolean(scheduler.pressure))).optional(),
  lanes: z.array(laneSchema).max(512).optional(),
  plugins: z.array(pluginSchema).max(64).optional(),
}).refine((snapshot) => new Set(snapshot.jobs.map((job) => job.id)).size === snapshot.jobs.length);
export const csrfSchema = z.object({ token: z.string().min(1).max(4096) });
// What an action answers: the sentence to show once it succeeded.
export const resultSchema = z.object({ message: z.string().min(1).max(4096) });
export const errorSchema = z.object({ error: z.string().min(1).max(4096) });
export const logSchema = z.object({ output: z.string().max(262144), truncated: z.boolean() });
// The lists are the controller's: each job names the one it belongs to.
export const waiting = (job) => job.list === "waiting";
export const running = (job) => job.list === "running";
const significanceSchema = z.object({
  feature: featureSchema, significant: z.boolean(), oneWorkload: z.boolean(), pinned: z.literal(["significant", "ignored"]).nullable(),
  differences: z.array(z.object({ metric: z.literal(["memory", "cpu", "duration"]), ratio: z.number().positive(),
    runs: integer.nonnegative(), median: z.number().nonnegative(), otherRuns: integer.nonnegative(), otherMedian: z.number().nonnegative() })).max(3),
});
const profileSchema = z.object({
  id: identitySchema, label: labelSchema, memberCount: integer.nonnegative(), variantCount: integer.nonnegative(),
  successCount: integer.nonnegative(), incompleteCount: integer.nonnegative(), peakMemoryBytes: integer.nonnegative(),
  peakCpuCores: nonnegative, lastRunAt: nonnegative.nullable(), memoryFloorBytes: integer.positive().nullable(),
  cpuFloorCores: z.number().positive().nullable(),
  // Absent from daemons that predate project grouping.
  project: z.string().min(1).optional(), operation: operationSchema.optional(), tool: z.string().max(32).optional(),
  confidence: z.literal(["unknown", "low", "medium", "high"]).optional(), confidenceText: z.string().min(1), confidenceTone: toneSchema, significantFeatures: z.array(featureSchema).max(256).optional(),
});
const controllerFields = {
  controllerAppliedRevision: integer.nonnegative().nullable(), controllerStatus: z.string().max(4096), controllerText: z.string().min(1).max(4096),
};
// The limits and refusals the controller publishes for the learning screens.
const ruleText = z.string().min(1).max(4096);
const learningRulesSchema = z.object({
  maxSelection: integer.positive(), maxCpuCores: integer.positive(), maxLabelLength: integer.positive(), maxMemoryBytes: integer.positive(), maxSearchLength: integer.positive(),
  cpuInvalid: ruleText, cpuNumberInvalid: ruleText, draftUnsaved: ruleText, labelInvalid: ruleText,
  memoryInvalid: ruleText, memoryNumberInvalid: ruleText, needDestination: ruleText, needOther: ruleText,
  searchInvalid: ruleText, selectionChanged: ruleText, selectionStale: ruleText, tooMany: ruleText, workloadChanged: ruleText,
});
export const profileCatalogSchema = z.object({
  revision: integer.nonnegative(), profiles: z.array(profileSchema).max(100), total: integer.nonnegative(),
  offset: integer.nonnegative(), limit: integer.min(1).max(100), ...controllerFields,
  projects: z.array(z.string().min(1)).max(500).optional(), rules: learningRulesSchema,
});
export const profileDetailSchema = z.object({
  revision: integer.nonnegative(), profile: profileSchema, ...controllerFields, rules: learningRulesSchema,
  members: z.array(z.object({ family: identitySchema, label: labelSchema, project: z.string(), executable: z.string(),
    features: featuresSchema.optional(), operation: operationSchema.optional(), tool: z.string().max(32).optional(),
    measurements: z.object({ variantCount: integer.nonnegative(), successCount: integer.nonnegative(), incompleteCount: integer.nonnegative(),
      peakMemoryBytes: integer.nonnegative(), peakCpuCores: nonnegative, lastRunAt: nonnegative.nullable() }).optional(),
  })).max(256),
  memberPage: z.object({ total: integer.nonnegative(), offset: integer.nonnegative(), limit: integer.min(1).max(256), query: z.string() }).optional(),
  inspectedFamily: identitySchema.optional(), message: z.string().max(4096).optional(),
  variants: z.array(z.object({ id: identitySchema, family: identitySchema, successCount: integer.nonnegative(),
    incompleteCount: integer.nonnegative(), lastRunAt: nonnegative.nullable(), peakMemoryBytes: integer.nonnegative(), peakCpuCores: nonnegative })).max(256),
  runs: z.array(z.object({ id: z.string().min(1).max(128), family: identitySchema, variant: identitySchema, machine: identitySchema,
    sampledAt: nonnegative, memoryBytes: integer.nonnegative(), cpuCores: nonnegative, cpuSeconds: nonnegative,
    durationSeconds: nonnegative, success: z.boolean(), features: featuresSchema.optional() })).max(100),
  prediction: predictionSchema.nullable(), predictionMachine: identitySchema.nullable(),
  significance: z.array(significanceSchema).max(256).optional(),
  truncated: z.object({ members: z.boolean(), variants: z.boolean(), runs: z.boolean() }),
});
// `agent-heavy settings get`: the headroom, in percent, and the range the controller accepts.
export const settingsSchema = z.object({
  "headroom.cpu": integer.min(1).max(100), "headroom.memory": integer.min(1).max(100),
  headroomRange: z.object({ cpuError: z.string().min(1), max: integer.positive(), memoryError: z.string().min(1), min: integer.positive(), text: z.string().min(1) }),
}).refine((settings) => settings.headroomRange.min <= settings.headroomRange.max
  && ["headroom.cpu", "headroom.memory"].every((key) => settings[key] >= settings.headroomRange.min && settings[key] <= settings.headroomRange.max));
// `agent-heavy advice --json`.
export const adviceSchema = z.object({
  action: z.literal(["raise", "lower", "keep"]), limit: integer.min(1).nullable(),
  otherAppsPressure: z.boolean(), reason: z.string().max(4096), tone: toneSchema, word: z.string().min(1), hint: z.string().max(256),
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
