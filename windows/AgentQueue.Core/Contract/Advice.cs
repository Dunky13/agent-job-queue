namespace AgentQueue.Core.Contract;

// What `agent-heavy advice --json` prints (wire.Advice in internal/wire/advice.go): whether the parallel limit should change,
// over the last 7 days at the current limit. Go words it (word, tone, reason, hint); nothing applies it. Read as strictly as the
// status: a member the contract does not name is an error, and so is a value of an enum Go does not define.

public enum AdviceAction { Keep, Raise, Lower }

public sealed class Advice
{
    public required AdviceAction Action { get; init; }
    public required string Hint { get; init; }
    public required int? Limit { get; init; }
    public required bool OtherAppsPressure { get; init; }
    public required string Reason { get; init; }
    public required AdviceSignals Signals { get; init; }
    public required Tone Tone { get; init; }
    public required string Word { get; init; }
}

public sealed class AdviceSignals
{
    public required int FinishedJobs { get; init; }
    public required double FullShare { get; init; }
    public required int Kills { get; init; }
    public required int MinutesAtLimit { get; init; }
    public required double OtherPressureShare { get; init; }
    public required int QueueKills { get; init; }
    public required double QueuePressureShare { get; init; }
    public required double WaitSeconds { get; init; }
}
