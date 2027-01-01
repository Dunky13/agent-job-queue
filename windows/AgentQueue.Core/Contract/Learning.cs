namespace AgentQueue.Core.Contract;

// What `agent-heavy profiles list|show|edit|combine|merge|split|reset|significance --json` print (wire.Catalog and wire.Detail in internal/wire/learning.go, pinned by
// TestLearningContractGolden into native/tests/fixtures/learning-*.json). Go decides what is learned, how sure it is, the estimate, the limits and the refusals
// (ADR 0014); the shell reads them as strictly as the status and shows them. A member the contract does not name is an error, a member Go always writes must be
// there (a nullable one may be null, never missing), and a word outside Go's vocabulary (a tool, an operation, a confidence, a tone, a pin, a metric, an estimate
// source) is refused and is not shown. The two members Go leaves out when empty (`omitempty`) are the only optional ones. One model reads both a group's detail
// and the answer to a change, which is the group after the change.

/// <summary>How sure Go is of a group's estimate on this computer, in Go's own vocabulary.</summary>
public enum LearningConfidence { Unknown, Low, Medium, High }

/// <summary>Where an estimate comes from, in Go's own vocabulary.</summary>
public enum LearningSource { Prior, Variant, Family }

/// <summary>The cost a difference is about; Go publishes exactly these three.</summary>
public enum LearningMetric { Memory, Cpu, Duration }

/// <summary>How the operator pinned a parameter; no pin is null.</summary>
public enum LearningPin { Significant, Ignored }

/// <summary>One workload group (<c>wire.Profile</c>). The three members that are null until there is something to say are nullable, and every member is required.</summary>
public sealed class LearningProfile
{
    public required LearningConfidence Confidence { get; init; }

    /// <summary>The confidence as a word, and its tone: Go words and tones it.</summary>
    public required string ConfidenceText { get; init; }

    public required Tone ConfidenceTone { get; init; }
    public required double? CpuFloorCores { get; init; }
    public required string Id { get; init; }
    public required int IncompleteCount { get; init; }
    public required string Label { get; init; }
    public required double? LastRunAt { get; init; }
    public required int MemberCount { get; init; }
    public required long? MemoryFloorBytes { get; init; }
    public required string Operation { get; init; }
    public required double PeakCpuCores { get; init; }
    public required long PeakMemoryBytes { get; init; }
    public required string Project { get; init; }
    public required List<string> SignificantFeatures { get; init; }
    public required int SuccessCount { get; init; }
    public required string Tool { get; init; }
    public required int VariantCount { get; init; }
}

/// <summary>The limits and refusals the screens apply before they send a change, in Go's own words (<c>wire.LearningRules</c>).</summary>
public sealed class LearningRules
{
    public required string CpuInvalid { get; init; }
    public required string CpuNumberInvalid { get; init; }
    public required string DraftUnsaved { get; init; }
    public required string LabelInvalid { get; init; }
    public required int MaxCpuCores { get; init; }
    public required int MaxLabelLength { get; init; }
    public required long MaxMemoryBytes { get; init; }
    public required int MaxSearchLength { get; init; }
    public required int MaxSelection { get; init; }
    public required string MemoryInvalid { get; init; }
    public required string MemoryNumberInvalid { get; init; }
    public required string NeedDestination { get; init; }
    public required string NeedOther { get; init; }
    public required string SearchInvalid { get; init; }
    public required string SelectionChanged { get; init; }
    public required string SelectionStale { get; init; }
    public required string TooMany { get; init; }
    public required string WorkloadChanged { get; init; }
}

/// <summary>One page of groups (<c>wire.Catalog</c>).</summary>
public sealed class LearningCatalog
{
    public required int? ControllerAppliedRevision { get; init; }
    public required string ControllerStatus { get; init; }

    /// <summary>Whether the controller has applied the learning, in the controller's words.</summary>
    public required string ControllerText { get; init; }

    public required int Limit { get; init; }
    public required int Offset { get; init; }
    public required List<LearningProfile> Profiles { get; init; }

    /// <summary>Every project, whatever the page or the filters.</summary>
    public required List<string> Projects { get; init; }

    public required int Revision { get; init; }
    public required LearningRules Rules { get; init; }
    public required int Total { get; init; }
}

public sealed class LearningMeasurements
{
    public required int IncompleteCount { get; init; }
    public required double? LastRunAt { get; init; }
    public required double PeakCpuCores { get; init; }
    public required long PeakMemoryBytes { get; init; }
    public required int SuccessCount { get; init; }
    public required int VariantCount { get; init; }
}

/// <summary>One workload (a job family) of a group.</summary>
public sealed class LearningMember
{
    public required string Executable { get; init; }
    public required string Family { get; init; }
    public required List<string> Features { get; init; }
    public required string Label { get; init; }
    public required LearningMeasurements Measurements { get; init; }
    public required string Operation { get; init; }
    public required string Project { get; init; }
    public required string Tool { get; init; }
}

/// <summary>Which of a group's workloads the detail lists.</summary>
public sealed class LearningMemberPage
{
    public required int Limit { get; init; }
    public required int Offset { get; init; }
    public required string Query { get; init; }
    public required int Total { get; init; }
}

public sealed class LearningVariant
{
    public required string Family { get; init; }
    public required string Id { get; init; }
    public required int IncompleteCount { get; init; }
    public required double? LastRunAt { get; init; }
    public required double PeakCpuCores { get; init; }
    public required long PeakMemoryBytes { get; init; }
    public required int SuccessCount { get; init; }
}

public sealed class LearningRun
{
    public required double CpuCores { get; init; }
    public required double CpuSeconds { get; init; }
    public required double DurationSeconds { get; init; }
    public required string Family { get; init; }
    public required List<string> Features { get; init; }
    public required string Id { get; init; }
    public required string Machine { get; init; }
    public required long MemoryBytes { get; init; }
    public required double SampledAt { get; init; }
    public required bool Success { get; init; }
    public required string Variant { get; init; }
}

public sealed class LearningDifference
{
    public required double Median { get; init; }
    public required LearningMetric Metric { get; init; }
    public required double OtherMedian { get; init; }
    public required int OtherRuns { get; init; }
    public required double Ratio { get; init; }
    public required int Runs { get; init; }
}

/// <summary>A parameter of a group that changes the cost, or that the operator pinned.</summary>
public sealed class LearningSignificance
{
    public required List<LearningDifference> Differences { get; init; }
    public required string Feature { get; init; }
    public required bool OneWorkload { get; init; }
    public required LearningPin? Pinned { get; init; }
    public required bool Significant { get; init; }
}

/// <summary>The estimate for a group on this computer (<c>wire.GroupPrediction</c>).</summary>
public sealed class LearningPrediction
{
    public required LearningConfidence Confidence { get; init; }
    public required double CpuCores { get; init; }
    public required double? DurationSeconds { get; init; }
    public required int FamilySamples { get; init; }
    public required long MemoryBytes { get; init; }
    public required int Samples { get; init; }
    public required LearningSource Source { get; init; }
}

/// <summary>Which lists of a detail hold fewer rows than exist.</summary>
public sealed class LearningTruncated
{
    public required bool Members { get; init; }
    public required bool Runs { get; init; }
    public required bool Variants { get; init; }
}

/// <summary>One group with a page of its workloads, its variants and its recent runs (<c>wire.Detail</c>); also Go's answer to every change.</summary>
public sealed class LearningDetail
{
    public required int? ControllerAppliedRevision { get; init; }
    public required string ControllerStatus { get; init; }
    public required string ControllerText { get; init; }

    /// <summary>Set only when one workload was inspected.</summary>
    public string? InspectedFamily { get; init; }

    public required LearningMemberPage MemberPage { get; init; }
    public required List<LearningMember> Members { get; init; }

    /// <summary>Set only on the result of a change: the sentence to show once it applied.</summary>
    public string? Message { get; init; }

    public required LearningPrediction? Prediction { get; init; }
    public required string? PredictionMachine { get; init; }
    public required LearningProfile Profile { get; init; }
    public required int Revision { get; init; }
    public required LearningRules Rules { get; init; }
    public required List<LearningRun> Runs { get; init; }
    public required List<LearningSignificance> Significance { get; init; }
    public required LearningTruncated Truncated { get; init; }
    public required List<LearningVariant> Variants { get; init; }
}

/// <summary>The list's filters. Each maps to a <c>profiles list</c> option; null or false means any.</summary>
public sealed record LearningFilter(string? Project = null, string? Tool = null, string? Confidence = null, bool Significant = false)
{
    /// <summary>The tools the Tool menu offers, in the Mac's order (<c>LearningFilter.tools</c>): Go's vocabulary, so a group with another tool is refused.</summary>
    public static readonly IReadOnlyList<string> Tools = ["go", "javascript", "python", "swift", "cargo", "make", "gmake", "just", "docker", "gradle", "maven", "xcode", "shell", "other"];

    /// <summary>The confidences the Confidence menu offers, in the Mac's order.</summary>
    public static readonly IReadOnlyList<string> Confidences = ["high", "medium", "low", "unknown"];

    /// <summary>The operations a group can have (<c>profileOperations</c> in Go).</summary>
    public static readonly IReadOnlyList<string> Operations = ["tests", "browser-tests", "native-tests", "race-tests", "full-tests", "build", "lint", "typecheck", "dependencies", "benchmark", "checks", "other"];

    public bool IsEmpty => this == new LearningFilter();
}

public static class LearningReader
{
    /// <summary>The Mac's server-side bound on the project names.</summary>
    public const int MaxProjects = 500;

    /// <summary>The groups to a page, as the Mac asks for them.</summary>
    public const int PageSize = 50;

    /// <summary>Reads a page of groups as Go publishes it.</summary>
    public static LearningCatalog Catalog(string raw)
    {
        var catalog = StrictJson.Parse<LearningCatalog>(raw, "learning catalog");
        if (catalog.Projects.Count > MaxProjects) throw new ContractException("The learning catalog does not match the queue contract: too many project names.");
        if (catalog.Offset < 0 || catalog.Total < 0 || catalog.Limit <= 0) throw new ContractException("The learning catalog does not match the queue contract: the page is not a page.");
        foreach (var profile in catalog.Profiles) Check(profile);
        Unique("group", catalog.Profiles.Select(p => p.Id));
        return catalog;
    }

    /// <summary>Reads one group as Go publishes it, which is also how Go answers a change.</summary>
    public static LearningDetail Detail(string raw)
    {
        var detail = StrictJson.Parse<LearningDetail>(raw, "learning group");
        Check(detail.Profile);
        foreach (var member in detail.Members)
        {
            if (!LearningFilter.Tools.Contains(member.Tool) || !LearningFilter.Operations.Contains(member.Operation))
                throw new ContractException($"The learning group does not match the queue contract: workload {member.Family} has an unknown kind.");
        }
        Unique("workload", detail.Members.Select(m => m.Family));
        Unique("variant", detail.Variants.Select(v => v.Id));
        Unique("run", detail.Runs.Select(r => r.Id));
        Unique("parameter", detail.Significance.Select(s => s.Feature));
        return detail;
    }

    private static void Check(LearningProfile profile)
    {
        if (!LearningFilter.Tools.Contains(profile.Tool)) throw new ContractException($"The learning group does not match the queue contract: unknown tool {profile.Tool}.");
        if (!LearningFilter.Operations.Contains(profile.Operation)) throw new ContractException($"The learning group does not match the queue contract: unknown operation {profile.Operation}.");
        if (profile.Id.Length == 0) throw new ContractException("The learning group does not match the queue contract: a group has no id.");
    }

    private static void Unique(string what, IEnumerable<string> ids)
    {
        var seen = new HashSet<string>(StringComparer.Ordinal);
        foreach (var id in ids)
        {
            if (!seen.Add(id)) throw new ContractException($"The learning answer does not match the queue contract: {what} {id} appears twice.");
        }
    }
}
