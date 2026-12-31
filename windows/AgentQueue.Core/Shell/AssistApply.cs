using System.Text.Json;
using AgentQueue.Core.Cli;
using AgentQueue.Core.Contract;

namespace AgentQueue.Core.Shell;

/// <summary>
/// What one suggestion does when it is applied, in the Mac's words and through the operations the app already calls (<c>AssistApply</c> in
/// <c>native/Assist/Assist.swift</c>; spec section 8.5). The effect is built from the suggestion's fields and the report's real labels, projects and
/// settings, never from the harness's words. A note, or a short id the report did not hold, maps to no operation and is refused with a sentence.
/// </summary>
public static class AssistApply
{
    private static AssistTarget Group(AssistSuggestion suggestion, int index, AssistPrepared prepared) =>
        suggestion.Groups is { } ids && index < ids.Count && prepared.Group(ids[index]) is { } target ? target : throw new ClientException(AssistWords.NoGroup);

    private static AssistWorkItem Workload(AssistSuggestion suggestion, AssistPrepared prepared) =>
        suggestion.Workload is { } id && prepared.Workload(id) is { } item && item.Group == suggestion.Groups?.FirstOrDefault() ? item : throw new ClientException(AssistWords.NoWorkload);

    // Only the two verdicts Go defines can be sent; Go refuses anything else, and so does the sheet before it asks.
    private static (string Feature, string Verdict) Pin(AssistSuggestion suggestion, AssistPrepared prepared) =>
        suggestion.Feature is { Length: > 0 } feature && suggestion.Pin is "significant" or "ignored"
            ? (prepared.RealFeature(feature), suggestion.Pin)
            : throw new ClientException(AssistWords.NoPin);

    private static string Name(AssistTarget target) => target.Project.Length == 0 ? $"‘{target.Label}’" : $"‘{target.Label}’ ({target.Project})";

    /// <summary>What Apply changes, from the report's real names and values.</summary>
    public static string Effect(AssistSuggestion suggestion, AssistPrepared prepared)
    {
        switch (suggestion.Kind)
        {
            case AssistKind.Merge:
                return $"Merge {Name(Group(suggestion, 0, prepared))} into {Name(Group(suggestion, 1, prepared))}";
            case AssistKind.Split:
            {
                var target = Group(suggestion, 0, prepared);
                return $"Split ‘{Workload(suggestion, prepared).Label}’ out of {Name(target)}";
            }
            case AssistKind.Label:
            {
                var target = Group(suggestion, 0, prepared);
                return suggestion.Label is { } label ? $"Rename {Name(target)} to ‘{label}’" : throw new ClientException(AssistWords.NoName);
            }
            case AssistKind.Pin:
            {
                var target = Group(suggestion, 0, prepared);
                var (feature, verdict) = Pin(suggestion, prepared);
                return $"Pin {feature} as {verdict} for {Name(target)}";
            }
            case AssistKind.Limit:
                return suggestion.Limit is { } limit ? $"Limit {(prepared.Machine.Limit is { } now ? now.ToString(System.Globalization.CultureInfo.InvariantCulture) : "none")} → {limit.ToString(System.Globalization.CultureInfo.InvariantCulture)}" : throw new ClientException(AssistWords.NoLimit);
            case AssistKind.Headroom:
            {
                var parts = new List<string>();
                if (suggestion.MemoryPercent is { } memory) parts.Add($"memory {prepared.Machine.HeadroomMemoryPercent.ToString(System.Globalization.CultureInfo.InvariantCulture)}% → {memory.ToString(System.Globalization.CultureInfo.InvariantCulture)}%");
                if (suggestion.CpuPercent is { } cpu) parts.Add($"CPU {prepared.Machine.HeadroomCpuPercent.ToString(System.Globalization.CultureInfo.InvariantCulture)}% → {cpu.ToString(System.Globalization.CultureInfo.InvariantCulture)}%");
                return parts.Count > 0 ? "Headroom " + string.Join(", ", parts) : throw new ClientException(AssistWords.NoHeadroom);
            }
            default:
                throw new ClientException(AssistWords.NoteOnly);
        }
    }

    /// <summary>The question Learning asks for the same change, or null for the kinds Learning applies directly.</summary>
    public static (string Title, string Message, string Action)? Confirmation(AssistSuggestion suggestion, AssistPrepared prepared)
    {
        try
        {
            return suggestion.Kind switch
            {
                AssistKind.Merge => AssistWords.ShareLearning(Group(suggestion, 0, prepared).Label, Group(suggestion, 1, prepared).Label),
                AssistKind.Split => AssistWords.Ungroup(Workload(suggestion, prepared).Label),
                _ => null,
            };
        }
        catch (ClientException)
        {
            // A suggestion Apply cannot build has no Apply to ask about.
            return null;
        }
    }

    // What Go reads of a workload correction: every member its operation names, each one present (a missing floor is an explicit null, which clears it).
    private sealed record Merge(int Revision, string TargetId);
    private sealed record Split(int Revision, string Family);
    private sealed record Edit(int Revision, string Label, long? MemoryFloorBytes, double? CpuFloorCores);
    private sealed record Significance(int Revision, string Feature, string Pin);

    private static string Json<T>(T request) => JsonSerializer.Serialize(request, StrictJson.Options);

    /// <summary>The existing operations one suggestion maps to, with the learning revision the sheet holds.</summary>
    public static IReadOnlyList<QueueCommand> Commands(AssistSuggestion suggestion, AssistPrepared prepared, int revision)
    {
        switch (suggestion.Kind)
        {
            case AssistKind.Merge:
            {
                var (from, into) = (Group(suggestion, 0, prepared), Group(suggestion, 1, prepared));
                return [QueueCommand.ProfilesChange("merge", from.Id, Json(new Merge(revision, into.Id)))];
            }
            case AssistKind.Split:
            {
                var target = Group(suggestion, 0, prepared);
                return [QueueCommand.ProfilesChange("split", target.Id, Json(new Split(revision, Workload(suggestion, prepared).Family)))];
            }
            case AssistKind.Label:
            {
                var target = Group(suggestion, 0, prepared);
                var label = suggestion.Label ?? throw new ClientException(AssistWords.NoName);
                // Edit replaces the floors too, so it keeps the ones the report saw.
                return [QueueCommand.ProfilesChange("edit", target.Id, Json(new Edit(revision, label, target.MemoryFloorBytes, target.CpuFloorCores)))];
            }
            case AssistKind.Pin:
            {
                var target = Group(suggestion, 0, prepared);
                var (feature, verdict) = Pin(suggestion, prepared);
                return [QueueCommand.ProfilesChange("significance", target.Id, Json(new Significance(revision, feature, verdict)))];
            }
            case AssistKind.Limit:
                return [QueueCommand.Limit(suggestion.Limit ?? throw new ClientException(AssistWords.NoLimit))];
            case AssistKind.Headroom:
            {
                var commands = new List<QueueCommand>();
                if (suggestion.MemoryPercent is { } memory) commands.Add(QueueCommand.Headroom(HeadroomKey.Memory, memory));
                if (suggestion.CpuPercent is { } cpu) commands.Add(QueueCommand.Headroom(HeadroomKey.Cpu, cpu));
                return commands.Count > 0 ? commands : throw new ClientException(AssistWords.NoHeadroom);
            }
            default:
                throw new ClientException(AssistWords.NoteOnly);
        }
    }

    /// <summary>
    /// The revision in the answer to a learning change, which every <c>profiles</c> operation answers with (the Learning detail), or null when the answer has none.
    /// A change Go accepted is applied whatever its answer says, so an answer this cannot read is not a failure: the sheet keeps its revision, and the next learning
    /// suggestion is refused as stale, in Go's words.
    /// shortcut: reads one member of a larger answer and not all of it; the answer's whole shape is the Learning page's, which this app does not have yet, so
    /// strict reading of it comes with that page. What it reads is strict: an object, with an integer revision.
    /// </summary>
    public static int? Revision(string raw)
    {
        try
        {
            using var document = JsonDocument.Parse(raw);
            if (document.RootElement.ValueKind == JsonValueKind.Object
                && document.RootElement.TryGetProperty("revision", out var revision)
                && revision.ValueKind == JsonValueKind.Number
                && revision.TryGetInt32(out var value)) return value;
        }
        catch (JsonException)
        {
            // Not JSON at all: the same as JSON of another shape.
        }
        return null;
    }
}
