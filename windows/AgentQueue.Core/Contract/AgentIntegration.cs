using System.Text.RegularExpressions;

namespace AgentQueue.Core.Contract;

// What `agent-heavy agents status|install|remove --json` prints (IntegrationSnapshot in internal/backend): every coding agent Go manages
// with the file it reads and whether the queue's marked section is in it, the instruction text for a harness this app does not manage and
// the file where the person lists one. Go decides all of it (ADR 0014); the page shows it. Read as strictly as the status: a member the
// contract does not name is an error, a required member must be present, and a list the Mac refuses is refused with the Mac's sentence.

public sealed class AgentRunner
{
    public required bool Configured { get; init; }
    public required string? Error { get; init; }
    public required string Id { get; init; }
    public required string Name { get; init; }
    public required string? Path { get; init; }
}

public sealed partial class AgentIntegration
{
    /// <summary>The id of the row that carries a registry error; no runner id can match it.</summary>
    public const string RegistryErrorId = "runners.json";

    public const string Unexpected = "Agent integration returned an unexpected runner list.";

    public required string Instruction { get; init; }

    /// <summary>The file where the person lists another harness, as Go resolves it on this machine, or null.</summary>
    public required string? Registry { get; init; }

    public required List<AgentRunner> Runners { get; init; }

    // The CLI's own id rule (^[a-z][a-z0-9-]{0,31}$), which the Linux client applies too. The Mac's ICU `$` also accepts a trailing newline; `\z` does not, as Go's own `$` does not.
    [GeneratedRegex("^[a-z][a-z0-9-]{0,31}\\z", RegexOptions.CultureInvariant)]
    private static partial Regex IdPattern();

    /// <summary>Parses Go's answer and refuses what the Mac refuses: no agents, an id that is not one, or an id that appears twice.</summary>
    public static AgentIntegration Parse(string raw)
    {
        var status = StrictJson.Parse<AgentIntegration>(raw, "agent integration status");
        var valid = status.Runners.Count > 0
            && status.Runners.All(r => r.Id == RegistryErrorId || IdPattern().IsMatch(r.Id))
            && status.Runners.Select(r => r.Id).Distinct(StringComparer.Ordinal).Count() == status.Runners.Count;
        return valid ? status : throw new ContractException(Unexpected);
    }
}
