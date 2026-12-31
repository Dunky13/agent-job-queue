namespace AgentQueue.Core.Contract;

// What `agent-heavy setup next --json` prints (`setupNextResult` in internal/backend, ADR 0014 decision 6): what the shell does now.
// On Windows Go answers none, wait or ask only: the installer owns the files, so there is nothing for the app to install or repair.
// Read as strictly as the other answers: a member the contract does not name is an error, and so is an action Go does not define.

public enum SetupAction { None, Install, Repair, Wait, Ask }

/// <summary>One recovery Go offers for an issue. Windows has two: <c>download-release</c> and <c>reveal</c>.</summary>
public sealed class SetupRecovery
{
    public required string Id { get; init; }
    public required string Title { get; init; }
    public required bool Destructive { get; init; }
}

public sealed class SetupJob
{
    public required int Id { get; init; }
    public required string Label { get; init; }
    public required string Status { get; init; }
}

/// <summary>A requirement the operator decides about: Go's title and sentence, the file it concerns, and what can be done.</summary>
public sealed class SetupIssue
{
    public required string Id { get; init; }
    public required string Title { get; init; }
    public required string Detail { get; init; }
    public string? Path { get; init; }
    public required List<SetupRecovery> Actions { get; init; }
    public List<SetupJob>? Jobs { get; init; }
}

public sealed class SetupRepair
{
    public required string Action { get; init; }
    public int? JobId { get; init; }
}

public sealed class SetupAnswer
{
    public required int SchemaVersion { get; init; }
    public required SetupAction Action { get; init; }
    public string? Reason { get; init; }
    public SetupRepair? Repair { get; init; }
    public List<SetupIssue>? Issues { get; init; }

    /// <summary>Parses Go's answer; a schema this app does not know is refused.</summary>
    public static SetupAnswer Parse(string raw)
    {
        var answer = StrictJson.Parse<SetupAnswer>(raw, "setup answer");
        if (answer.SchemaVersion != 1) throw new ContractException($"Setup answered with schema version {answer.SchemaVersion}, which this app does not understand.");
        return answer;
    }
}
