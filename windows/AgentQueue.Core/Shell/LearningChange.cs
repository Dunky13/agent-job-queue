using System.Globalization;
using System.Text.Json;
using AgentQueue.Core.Cli;
using AgentQueue.Core.Contract;

namespace AgentQueue.Core.Shell;

/// <summary>A group or a workload picked for a merge.</summary>
/// <param name="Identity">The group's id, or the workload's family.</param>
/// <param name="SourceGroup">The group the item sits in (a group sits in itself).</param>
/// <param name="Revision">The revision of the answer it was picked from.</param>
public sealed record LearningItem(string Identity, string Label, bool IsGroup, string SourceGroup, int Revision)
{
    public static LearningItem Group(string id, string label, int revision) => new(id, label, true, id, revision);

    public static LearningItem Workload(string family, string label, string group, int revision) => new(family, label, false, group, revision);

    public string Key => (IsGroup ? "group:" : "workload:") + Identity;
}

/// <summary>What a merge will take, across pages, filters and groups (the Mac's <c>mergeSelection</c>).</summary>
public sealed class LearningSelection
{
    private readonly List<LearningItem> items = [];

    public IReadOnlyList<LearningItem> Items => items;

    public bool IsEmpty => items.Count == 0;

    public bool Contains(LearningItem item) => items.Any(picked => picked.Key == item.Key);

    public void Clear() => items.Clear();

    /// <summary>
    /// Adds the item, or takes it out when it is there. The selection is bounded, and every item is from one reading of the learning: Go's own sentences say which refusal
    /// this is (null when the item was added or removed).
    /// </summary>
    public string? Toggle(LearningItem item, LearningRules rules)
    {
        var at = items.FindIndex(picked => picked.Key == item.Key);
        if (at >= 0)
        {
            items.RemoveAt(at);
            return null;
        }
        if (items.Count >= rules.MaxSelection) return rules.TooMany;
        if (items.Count > 0 && items[0].Revision != item.Revision) return rules.SelectionStale;
        items.Add(item);
        return null;
    }

    /// <summary>The selected groups, which are the possible destinations of a merge.</summary>
    public IReadOnlyList<LearningItem> Targets => items.Where(item => item.IsGroup).ToList();

    /// <summary>A selected workload whose own group is selected too moves with that group: it is neither sent nor counted on its own.</summary>
    public bool MovesWithItsGroup(LearningItem item) => !item.IsGroup && items.Any(picked => picked.IsGroup && picked.Identity == item.SourceGroup);

    /// <summary>"To merge: 2 groups and 1 workload".</summary>
    public string Summary(CultureInfo culture)
    {
        var groups = items.Count(item => item.IsGroup);
        var workloads = items.Count(item => !item.IsGroup && !MovesWithItsGroup(item));
        var parts = new[] { (groups, "group"), (workloads, "workload") }.Where(p => p.Item1 > 0).Select(p => LearningWords.Plural(p.Item1, p.Item2, culture));
        return LearningWords.ToMerge + string.Join(" and ", parts);
    }
}

/// <summary>What the corrections fields hold.</summary>
public sealed record LearningDraft(string Label, string Memory, string Cpu, MemoryUnit Unit);

/// <summary>
/// A change ready to send: the operation, the group it names, the body Go reads, and what the answer must be. Each body carries the revision of what the person was looking at
/// and nothing Go would not take; a change made elsewhere since is refused by Go in its own words, never overwritten.
/// </summary>
public sealed record LearningChange(string Operation, string Id, string Payload, bool MovesSelection = false, string? Expect = null)
{
    // What Go reads of a workload correction: every member its operation names, each one present (a missing floor or pin is an explicit null, which clears it).
    private sealed record Combine(int Revision, List<string> ProfileIds, List<string> Families);

    private sealed record Split(int Revision, string Family);

    private sealed record Reset(int Revision, bool Confirm);

    private sealed record Edit(int Revision, string Label, long? MemoryFloorBytes, double? CpuFloorCores);

    private static string Json<T>(T body) => JsonSerializer.Serialize(body, StrictJson.Options);

    /// <summary>Whether Go's answer is the group this change was about, as the Mac checks it before it shows the result.</summary>
    public bool Accepts(LearningDetail answer) =>
        (MovesSelection || answer.Profile.Id == Id) && (Expect is null || Expect == answer.Profile.Id) && (Operation != "split" || answer.Profile.Id != Id);

    /// <summary>The refusal a change that cannot be made says, or null: a merge needs a group to keep, something to move into it, and a selection that was reviewed.</summary>
    public static (LearningChange? Change, string? Refusal) Merge(LearningSelection selection, string target, LearningRules rules)
    {
        if (selection.Items.Count == 0) return (null, rules.NeedOther);
        if (target.Length != 64 || !target.All(c => char.IsAsciiDigit(c) || c is >= 'a' and <= 'f')) return (null, rules.NeedDestination);
        if (!selection.Targets.Any(item => item.Identity == target)) return (null, rules.NeedDestination);
        var groups = selection.Items.Where(item => item.IsGroup && item.Identity != target).Select(item => item.Identity).ToList();
        var families = selection.Items.Where(item => !item.IsGroup && !selection.MovesWithItsGroup(item)).Select(item => item.Identity).ToList();
        if (groups.Count == 0 && families.Count == 0) return (null, rules.NeedOther);
        return (new LearningChange("combine", target, Json(new Combine(selection.Items[0].Revision, groups, families)), MovesSelection: true, Expect: target), null);
    }

    /// <summary>Moves one workload of a group into a group of its own; null when the group has nothing to split or the workload is not in it.</summary>
    public static LearningChange? SplitOut(LearningDetail detail, string family) =>
        detail.Profile.MemberCount > 1 && detail.Members.Any(m => m.Family == family)
            ? new LearningChange("split", detail.Profile.Id, Json(new Split(detail.Revision, family)), MovesSelection: true)
            : null;

    /// <summary>Pins a parameter as significant or ignored, or clears the pin with null. Only a parameter the group lists can be pinned.</summary>
    public static LearningChange? PinOf(LearningDetail detail, string feature, LearningPin? pin) =>
        detail.Significance.Any(s => s.Feature == feature)
            ? new LearningChange("significance", detail.Profile.Id, PinJson(detail.Revision, feature, pin))
            : null;

    private static string PinJson(int revision, string feature, LearningPin? pin) =>
        Json(new Dictionary<string, object?> { ["revision"] = revision, ["feature"] = feature, ["pin"] = pin?.Wire() });

    /// <summary>Removes the group's measured runs, once confirmed.</summary>
    public static LearningChange ResetOf(LearningDetail detail) => new("reset", detail.Profile.Id, Json(new Reset(detail.Revision, true)));

    /// <summary>
    /// The corrections as Go takes them, or Go's own sentence for what is wrong with a field. A floor the person has not touched is sent back as it was, exactly, so a number
    /// shown rounded never changes the stored one; a blank field is an explicit null (automatic).
    /// </summary>
    public static (LearningChange? Change, string? Refusal) EditOf(LearningDetail detail, LearningDraft draft, string sign)
    {
        var rules = detail.Rules;
        var label = draft.Label.Trim();
        if (label.Length == 0 || new System.Globalization.StringInfo(label).LengthInTextElements > rules.MaxLabelLength || label.Any(char.IsControl)) return (null, rules.LabelInvalid);
        var profile = detail.Profile;
        var memoryUnchanged = profile.MemoryFloorBytes is { } bytes && draft.Memory.Trim() == LearningNumbers.Text(bytes / LearningNumbers.Bytes(draft.Unit), sign);
        var cpuUnchanged = profile.CpuFloorCores is { } cores && draft.Cpu.Trim() == LearningNumbers.Text(cores, sign);
        long? memoryFloor;
        if (memoryUnchanged) memoryFloor = profile.MemoryFloorBytes;
        else
        {
            var (memory, why) = LearningNumbers.Parse(draft.Memory);
            if (why is { } refusal) return (null, Refused(refusal, rules.MemoryNumberInvalid, draft.Memory, sign));
            var asBytes = memory * LearningNumbers.Bytes(draft.Unit);
            if (asBytes is { } wanted && (wanted < 1 || wanted > rules.MaxMemoryBytes)) return (null, rules.MemoryInvalid);
            memoryFloor = asBytes is { } rounded ? (long)Math.Round(rounded, MidpointRounding.AwayFromZero) : null;
        }
        double? cpuFloor;
        if (cpuUnchanged) cpuFloor = profile.CpuFloorCores;
        else
        {
            var (cpu, why) = LearningNumbers.Parse(draft.Cpu);
            if (why is { } refusal) return (null, Refused(refusal, rules.CpuNumberInvalid, draft.Cpu, sign));
            if (cpu > rules.MaxCpuCores) return (null, rules.CpuInvalid);
            cpuFloor = cpu;
        }
        return (new LearningChange("edit", profile.Id, Json(new Edit(detail.Revision, label, memoryFloor, cpuFloor))), null);
    }

    private static string Refused(NumberRefusal why, string invalid, string typed, string sign) => why == NumberRefusal.Invalid ? invalid : LearningNumbers.Hint(typed, sign);

    /// <summary>The fields a group's corrections start from.</summary>
    public static LearningDraft DraftOf(LearningDetail detail, MemoryUnit unit, string sign) => new(
        detail.Profile.Label,
        detail.Profile.MemoryFloorBytes is { } bytes ? LearningNumbers.Text(bytes / LearningNumbers.Bytes(unit), sign) : "",
        detail.Profile.CpuFloorCores is { } cores ? LearningNumbers.Text(cores, sign) : "",
        unit);

    /// <summary>Whether the fields hold something the group does not: a field Go would refuse counts as an edit.</summary>
    public static bool IsUnsaved(LearningDetail detail, LearningDraft draft, string sign)
    {
        var (change, _) = EditOf(detail, draft, sign);
        if (change is null) return true;
        using var body = JsonDocument.Parse(change.Payload);
        var profile = detail.Profile;
        var root = body.RootElement;
        return root.GetProperty("label").GetString() != profile.Label
            || !Same(root.GetProperty("memoryFloorBytes"), profile.MemoryFloorBytes)
            || !Same(root.GetProperty("cpuFloorCores"), profile.CpuFloorCores);
    }

    private static bool Same(JsonElement sent, double? stored) =>
        sent.ValueKind == JsonValueKind.Null ? stored is null : stored is { } value && sent.GetDouble() == value;
}
