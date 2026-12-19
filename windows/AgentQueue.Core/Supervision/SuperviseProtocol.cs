using AgentQueue.Core.Contract;

namespace AgentQueue.Core.Supervision;

/// <summary>
/// One line of <c>agent-heavy supervise</c>'s status channel (<c>superviseLine</c> in Go). Go writes it and ships in
/// the same build, so a line with an unknown member, type, helper, phase or state, or a <c>running</c> phase
/// without its pid, is refused and never half-read (ADR 0014, decision 8).
/// </summary>
public sealed class SuperviseLine
{
    public required string Type { get; init; }
    public string? Helper { get; init; }
    public string? Phase { get; init; }
    public int? Pid { get; init; }
    public string? Reason { get; init; }
    public string? State { get; init; }
    public string? Message { get; init; }
}

public static class SuperviseProtocol
{
    public static readonly IReadOnlySet<string> Helpers = new HashSet<string> { "queue", "resources", "remote" };
    private static readonly HashSet<string> Types = ["helper", "startup", "error", "stopped"];
    private static readonly HashSet<string> Phases = ["starting", "running", "failed", "waiting-to-restart", "adopted", "stopping", "stopped"];
    private static readonly HashSet<string> States = ["starting", "ready", "failed"];

    public static SuperviseLine ParseLine(string json)
    {
        var line = StrictJson.Parse<SuperviseLine>(json, "supervise status line");
        string? problem = null;
        // Go omits what a line does not use, so a null, and a member that does not belong to the line's type, is not Go's.
        using (var document = System.Text.Json.JsonDocument.Parse(json))
        {
            var members = document.RootElement.EnumerateObject().ToList();
            var allowed = line.Type switch
            {
                "helper" => new[] { "type", "helper", "phase", "pid", "reason" },
                "startup" => ["type", "state", "message"],
                "error" => ["type", "message"],
                _ => ["type"],
            };
            if (members.Any(m => m.Value.ValueKind == System.Text.Json.JsonValueKind.Null)) problem = "a null member";
            else if (members.Select(m => m.Name).FirstOrDefault(name => !allowed.Contains(name)) is { } stray) problem = $"member \"{stray}\" does not belong to a \"{line.Type}\" line";
        }
        if (problem is not null) { /* reported below */ }
        else if (!Types.Contains(line.Type)) problem = $"unknown type \"{line.Type}\"";
        else if (line.Pid is <= 0) problem = "a pid that is not positive";
        else if (line.Type == "helper")
        {
            if (line.Helper is null || !Helpers.Contains(line.Helper)) problem = $"unknown helper \"{line.Helper}\"";
            else if (line.Phase is null || !Phases.Contains(line.Phase)) problem = $"unknown phase \"{line.Phase}\"";
            else if ((line.Phase == "running") != (line.Pid is not null)) problem = "a running phase without a pid, or a pid without one";
        }
        else if (line.Type == "startup" && (line.State is null || !States.Contains(line.State))) problem = $"unknown state \"{line.State}\"";
        return problem is null ? line : throw new ContractException($"The supervise status line does not match the contract: {problem}.");
    }

    /// <summary>The commands <c>supervise</c> reads on standard input, one JSON line each.</summary>
    public static class Command
    {
        public const string Retry = "{\"command\":\"retry\"}\n";
        public const string StopWaiting = "{\"command\":\"stop-waiting\"}\n";
        public const string Stop = "{\"command\":\"stop\"}\n";

        public static string PhoneAccess(bool enabled) => $"{{\"command\":\"phone-access\",\"enabled\":{(enabled ? "true" : "false")}}}\n";
    }
}
