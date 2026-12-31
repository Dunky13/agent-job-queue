namespace AgentQueue.Core.Contract;

// These types mirror internal/wire (status.go, policy.go). Go decides every word, tone and action state;
// nothing here derives one (ADR 0014). Members Go omits when empty are nullable and not required; members it
// always writes are required, and a null is accepted only where Go writes a pointer.

// Enum-like fields are enums, read by an exact-name converter (StrictEnumConverter): a value Go does not
// define is a ContractException at the boundary, never a string the shell has to guess about. The sets mirror the
// Swift enums in native/Client/QueueModels.swift.
public enum Tone { Neutral, Positive, Caution, Critical }

public enum MarkState { Idle, Running, Paused, Draining, Attention }

public enum JobList { Running, Waiting, Finished }

public enum JobIcon { Running, Paused, Waiting, Failed, Succeeded, Stopped }

public enum HogCategory { Containers, Simulators, Agents, Browsers, Ides, Queue, Other }

public enum OverHeadroom { Memory, Cpu, Both }

public enum SchedulingMode { Fixed, Adaptive }

public sealed class Snapshot
{
    public required List<Job> Jobs { get; init; }
    public List<Lane>? Lanes { get; init; }
    public List<Plugin>? Plugins { get; init; }
    public required QueueSummary Queue { get; init; }
    public Scheduler? Scheduler { get; init; }
    public required string UpdatedAt { get; init; }
}

public sealed class QueueSummary
{
    public QueueActions? Actions { get; init; }
    public required string ActiveText { get; init; }
    public string? DrainError { get; init; }
    public string? DrainUntil { get; init; }
    public required bool LegacyOccupied { get; init; }
    public required int? Limit { get; init; }
    public required MarkState Mark { get; init; }
    public required bool PausedByRestart { get; init; }
    public string? PausedText { get; init; }
    public required int RecentFailures { get; init; }
    public required int Running { get; init; }
    public required string Status { get; init; }
    public required string StatusWord { get; init; }
    public required Tone Tone { get; init; }
    public required int Waiting { get; init; }
}

public sealed class Confirm
{
    public required string Action { get; init; }
    public required string Body { get; init; }
    public required string Decline { get; init; }
    public required string Title { get; init; }
}

public class ActionState
{
    public Confirm? Confirm { get; init; }
    public required bool Enabled { get; init; }
    public string? Reason { get; init; }
    public required bool Visible { get; init; }
}

public sealed class Choice<T>
{
    public required bool Enabled { get; init; }
    public required string Label { get; init; }
    public required T Value { get; init; }
}

public sealed class ChoiceAction<T> : ActionState
{
    public required List<Choice<T>> Choices { get; init; }
}

public sealed class DrainAction : ActionState
{
    public required List<Choice<int>> Choices { get; init; }
    public required string Effect { get; init; }
}

public sealed class QueueActions
{
    public required DrainAction Drain { get; init; }
    public required ChoiceAction<int> Limit { get; init; }
    public required ActionState Resume { get; init; }
    public required ChoiceAction<string> Scheduling { get; init; }
    public required ActionState Undrain { get; init; }
}

public sealed class JobActions
{
    public required ActionState Cancel { get; init; }
    public required ActionState Last { get; init; }
    public required ActionState Next { get; init; }
    public required ActionState OpenLog { get; init; }
    public required ActionState Pause { get; init; }
    public required ActionState Resume { get; init; }
    public required ActionState Start { get; init; }
}

public sealed class Tag
{
    public required bool Accent { get; init; }
    public required string Text { get; init; }
}

public sealed class Job
{
    public required JobActions Actions { get; init; }
    public required string Branch { get; init; }
    public required bool CanCancel { get; init; }
    public required bool CanReorder { get; init; }
    public required bool CanStart { get; init; }
    /// <summary>The command line as submitted; absent for a lease and for a job from before commands were recorded.</summary>
    public string? Command { get; init; }
    public required string Directory { get; init; }
    /// <summary>Go's tone for a running job's elapsed time: caution once it passes its estimate.</summary>
    public required Tone ElapsedTone { get; init; }
    public required string Executable { get; init; }
    public required int? ExitCode { get; init; }
    public required string? FinishedAt { get; init; }
    public required JobIcon Icon { get; init; }
    public required int Id { get; init; }
    public string? Kind { get; init; }
    public string? Lane { get; init; }
    public required JobList List { get; init; }
    public required string LogPath { get; init; }
    public required string Phase { get; init; }
    public required string PhaseText { get; init; }
    public required int Priority { get; init; }
    public required string Project { get; init; }
    public required int? QueuePosition { get; init; }
    public Resources? Resources { get; init; }
    public required string? StartedAt { get; init; }
    public required string State { get; init; }
    /// <summary>Whether the row's detail line names the status word; a plain running job's does not.</summary>
    public required bool StatusInLine { get; init; }
    /// <summary>Whether the job is its command's own failure, as the queue's recent failures count it (a kill or a stop is not one).</summary>
    public required bool CountsAsFailure { get; init; }
    public required string StatusWord { get; init; }
    public required string? SubmittedAt { get; init; }
    public required List<Tag> Tags { get; init; }
    public required string Title { get; init; }
    public required Tone Tone { get; init; }
    public required string WaitDetail { get; init; }
    public required bool WaitInline { get; init; }

    // The lease members Go flattens into the job when it is a lease; all are present or none is.
    public string? ExpiresAt { get; init; }
    public string? GrantedAt { get; init; }
    public string? Label { get; init; }
    public Dictionary<string, string>? Meta { get; init; }
    public bool? OwnerAlive { get; init; }
    public int? OwnerPid { get; init; }
    public int? Position { get; init; }
    public string? QueuedAt { get; init; }
    public string? Reason { get; init; }
    public string? RenewedAt { get; init; }
}

public sealed class Resources
{
    public required Decision? Decision { get; init; }
    public Learning? Learning { get; init; }
    public required Observation? Observed { get; init; }
    public required Prediction Prediction { get; init; }
}

public sealed class Decision
{
    public required bool Allowed { get; init; }
    public required string Reason { get; init; }
}

public sealed class Learning
{
    public List<string>? Features { get; init; }
    public required string Id { get; init; }
    public required string Label { get; init; }
    public string? Operation { get; init; }
    public required string Reason { get; init; }
}

public sealed class Observation
{
    public required bool Complete { get; init; }
    public required double CpuCores { get; init; }
    public required double CpuSeconds { get; init; }
    public required double DurationSeconds { get; init; }
    public required double MemoryBytes { get; init; }
    public required double PeakMemoryBytes { get; init; }
    public required double Samples { get; init; }
}

public sealed class Prediction
{
    public required string Confidence { get; init; }
    public required double CpuCores { get; init; }
    public required double? DurationSeconds { get; init; }
    public double? FamilySamples { get; init; }
    public required double MemoryBytes { get; init; }
    public required double Samples { get; init; }
    public required string Source { get; init; }
}

public sealed class Scheduler
{
    public required bool Available { get; init; }
    public required Brake? Brake { get; init; }
    public BrakeState? BrakeState { get; init; }
    public required bool FloorOverHeadroom { get; init; }
    public Headroom? Headroom { get; init; }
    public List<Hog>? Hogs { get; init; }
    public required Host? Host { get; init; }
    public required SchedulingMode Mode { get; init; }
    public required List<Note> Notes { get; init; }
    public OverHeadroom? OverHeadroom { get; init; }
    public string? OverHeadroomText { get; init; }
    public OverHeadroomValues? OverHeadroomValues { get; init; }
    public Pressure? Pressure { get; init; }
    public required string Reason { get; init; }
    public required string Summary { get; init; }
    public required string? UpdatedAt { get; init; }
}

public sealed class Brake
{
    public required bool Engaged { get; init; }
    public required string Reason { get; init; }
}

public sealed class BrakeState
{
    public required string Detail { get; init; }
    public required Tone Tone { get; init; }
    public required string Word { get; init; }
}

public sealed class Pressure
{
    public required Tone Tone { get; init; }
    public required string Word { get; init; }
}

public sealed class OverHeadroomValues
{
    public required double CpuIdleShare { get; init; }
    public required long MemoryFreeBytes { get; init; }
    public required double MemoryFreeShare { get; init; }
}

public sealed class Headroom
{
    public required string CpuLabel { get; init; }
    public required double CpuShare { get; init; }
    public required string MemoryLabel { get; init; }
    public required double MemoryShare { get; init; }
}

public sealed class Note
{
    public required string Detail { get; init; }
    public required string Text { get; init; }
}

public sealed class Hog
{
    public required HogCategory Category { get; init; }
    public required double CpuCores { get; init; }
    public required long MemoryBytes { get; init; }
    public required string Name { get; init; }
    public required int Processes { get; init; }
    public string? Suggestion { get; init; }
}

public sealed class Host
{
    public required double AvailableMemoryBytes { get; init; }
    public bool? Complete { get; init; }
    public required double CpuBusyCores { get; init; }
    public required double CpuCores { get; init; }
    public required double DiskFreeBytes { get; init; }
    public required string Machine { get; init; }
    public required string MemoryPressure { get; init; }
    public required double SampledAt { get; init; }
    public required double SwapInBytesPerSecond { get; init; }
    public required double SwapOutBytesPerSecond { get; init; }
    public required double SwapUsedBytes { get; init; }
    public required double TotalMemoryBytes { get; init; }
}

public sealed class Lane
{
    public required int? Concurrency { get; init; }
    public required int Held { get; init; }
    public required string Label { get; init; }
    public required string Name { get; init; }
    public required string? Plugin { get; init; }
    public required int Priority { get; init; }
    public bool? Removed { get; init; }
    public required int Running { get; init; }
    public required bool SharesLimit { get; init; }
    public required int Waiting { get; init; }
}

public sealed class Plugin
{
    public required string? Error { get; init; }
    public required List<string> Lanes { get; init; }
    public required bool Loaded { get; init; }
    public required string Name { get; init; }
    public required string? Warning { get; init; }
}

/// <summary>The sentence an accepted change answers with (<c>wire.Result</c>).</summary>
public sealed class ActionResult
{
    public required string Message { get; init; }
}

/// <summary>What a failed controller writes when it reports structured errors.</summary>
public sealed class ControllerFailure
{
    public required string Error { get; init; }

    /// <summary>Only <c>agent-remote configure</c> sets it, and only to <c>password</c>, for its refusal of the password itself: no lock, no failed enable and no bad port is about that field.</summary>
    public string? Kind { get; init; }
}
