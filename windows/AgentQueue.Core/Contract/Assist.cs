namespace AgentQueue.Core.Contract;

// What `agent-heavy assist prepare --json` and `assist parse FILE --json` print (wire.AssistPrepared and wire.AssistResult in internal/wire/assist.go,
// pinned by TestAssistContractGolden into assist-prepared.json and assist-result.json). Go decides the report, the exact text, the command and
// what an answer may hold (ADR 0007, ADR 0014); the shell shows it. Read as strictly as the status: a member the contract does not name is an
// error, a member Go always writes must be there (a nullable one may be null, never missing), and a suggestion kind Go does not define is refused
// and is not a note. The members Go leaves out when empty (`omitempty`) are the only optional ones.

public sealed class AssistRunner
{
    public required string Id { get; init; }
    public required string Name { get; init; }
}

/// <summary>The real group behind a short id, its real label and project, and the floors a label change must keep.</summary>
public sealed class AssistTarget
{
    public required double? CpuFloorCores { get; init; }
    public required string Id { get; init; }
    public required string Label { get; init; }
    public required long? MemoryFloorBytes { get; init; }
    public required string Project { get; init; }
}

/// <summary>The real workload behind a short id: the family to split out, its group's short id and its real label.</summary>
public sealed class AssistWorkItem
{
    public required string Family { get; init; }
    public required string Group { get; init; }
    public required string Label { get; init; }
}

public sealed class AssistBrake
{
    public required bool Engaged { get; init; }
    public required string Reason { get; init; }
}

/// <summary>The settings Apply would change, as the report saw them.</summary>
public sealed class AssistMachine
{
    public required AssistBrake? Brake { get; init; }
    public required double CpuCores { get; init; }
    public required bool FloorOverHeadroom { get; init; }
    public required int HeadroomCpuPercent { get; init; }
    public required int HeadroomMemoryPercent { get; init; }
    public required int? Limit { get; init; }
    public required long MemoryBytes { get; init; }
    public required string Mode { get; init; }
    public required int Running { get; init; }
    public required int Waiting { get; init; }
}

/// <summary>What one Ask agent sends and how its short ids map back. The mapping never leaves this computer outside the prompt.</summary>
public sealed class AssistPrepared
{
    /// <summary>The argv Go resolved for this computer: the preset's, or the runner's own <c>assistCommand</c>.</summary>
    public required List<string> Command { get; init; }

    /// <summary>The real script and flag features behind the report's pseudonyms. Go writes a nil map as null.</summary>
    public required Dictionary<string, string>? Features { get; init; }

    public required Dictionary<string, AssistTarget>? Groups { get; init; }
    public required AssistMachine Machine { get; init; }

    /// <summary>False for a command the person configured, which is the one the sheet warns about.</summary>
    public required bool Preset { get; init; }

    /// <summary>The exact text for the harness's standard input.</summary>
    public required string Prompt { get; init; }

    public required int Revision { get; init; }
    public required string Runner { get; init; }
    public required List<AssistRunner> Runners { get; init; }
    public required Dictionary<string, AssistWorkItem>? Workloads { get; init; }

    public AssistTarget? Group(string shortId) => Groups is not null && Groups.TryGetValue(shortId, out var found) ? found : null;

    public AssistWorkItem? Workload(string shortId) => Workloads is not null && Workloads.TryGetValue(shortId, out var found) ? found : null;

    /// <summary>The real feature behind a pseudonym, or the name as it came.</summary>
    public string RealFeature(string feature) => Features is not null && Features.TryGetValue(feature, out var real) ? real : feature;

    /// <summary>The harness's name as the runners name it, or the words for one that is not listed.</summary>
    public string RunnerName => Runners.FirstOrDefault(r => r.Id == Runner)?.Name ?? "the harness";
}

/// <summary>The closed set of suggestion kinds (spec section 8.4). One Go does not name is a contract error, never a note.</summary>
public enum AssistKind { Merge, Split, Label, Limit, Headroom, Pin, Note }

/// <summary>One suggested change; each kind carries exactly its own fields, and a member Go omits when empty is absent here.</summary>
public sealed class AssistSuggestion
{
    public int? CpuPercent { get; init; }
    public string? Feature { get; init; }
    public List<string>? Groups { get; init; }
    public required AssistKind Kind { get; init; }
    public string? Label { get; init; }
    public int? Limit { get; init; }
    public int? MemoryPercent { get; init; }
    public string? Pin { get; init; }
    public required string Rationale { get; init; }
    public required string Title { get; init; }
    public string? Workload { get; init; }
}

/// <summary>A harness's answer as <c>assist parse</c> decoded it.</summary>
public sealed class AssistResult
{
    public required List<AssistSuggestion> Suggestions { get; init; }
    public required string Summary { get; init; }
    public required int Version { get; init; }
}

public static class AssistReader
{
    /// <summary>
    /// Reads <c>assist prepare</c> strictly, and refuses what could not be shown or run: no command, no text, or a runner the answer does not list. Whether the
    /// executable is an absolute path of this computer is checked where it is run (<c>AssistHarness</c>), so the recorded answers Go wrote on another system still read.
    /// </summary>
    public static AssistPrepared Prepared(string raw)
    {
        var prepared = StrictJson.Parse<AssistPrepared>(raw, "assist report");
        if (prepared.Command.Count == 0 || prepared.Command[0].Length == 0) throw new ContractException("The assist report named no command.");
        if (prepared.Prompt.Length == 0) throw new ContractException("The assist report gave no text to send.");
        if (!prepared.Runners.Any(r => r.Id == prepared.Runner)) throw new ContractException("The assist report chose a runner it does not list.");
        return prepared;
    }

    /// <summary>Reads <c>assist parse</c> strictly: only version 1.</summary>
    public static AssistResult Result(string raw)
    {
        var result = StrictJson.Parse<AssistResult>(raw, "assist answer");
        return result.Version == 1 ? result : throw new ContractException($"The assist answer is version {result.Version}, not 1.");
    }
}
