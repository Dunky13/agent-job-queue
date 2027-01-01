using System.Globalization;
using AgentQueue.Core.Contract;

namespace AgentQueue.Core.Shell;

/// <summary>The Mac's words for picking waiting jobs and moving them together (<c>QueueSection.swift</c>).</summary>
public static class SelectionWords
{
    public const string Clear = "Clear", MoveToTop = "Move to top", MoveToEnd = "Move to end";
    public const string CheckboxHelp = "Select to move together with other waiting jobs";
    public const string TopHelp = "Run the selected jobs next, in the order they have", EndHelp = "Run the selected jobs last, in the order they have";

    /// <summary>What a row says of itself to a screen reader while it is picked.</summary>
    public const string Picked = "Picked to move";

    /// <summary>Said when the last pick goes.</summary>
    public const string Cleared = "Selection cleared";

    public static string Checkbox(int id) => $"Select job {id.ToString(CultureInfo.InvariantCulture)}";
    public static string Count(int count) => $"{count.ToString(CultureInfo.InvariantCulture)} selected";
}

/// <summary>
/// Which waiting jobs are picked to move together, with the Mac's rules: a job is pickable while more than one waits and Go lets it run next, and one that
/// stops waiting leaves the selection. Shift extends from the last pick over the rows as they are shown, as in a Windows list.
/// </summary>
public sealed class QueueSelection
{
    private readonly HashSet<int> picked = [];
    private List<Job> pickable = [];
    private int? anchor;

    public void Sync(IEnumerable<Job> jobs)
    {
        var waiting = jobs.Where(j => j.List == JobList.Waiting).ToList();
        pickable = waiting.Count > 1 ? [.. waiting.Where(j => j.Actions.Next.Enabled)] : [];
        picked.IntersectWith(pickable.Select(j => j.Id));
    }

    public bool CanPick(int id) => pickable.Any(j => j.Id == id);

    public bool IsPicked(int id) => picked.Contains(id);

    /// <summary>The picked jobs in the order they wait.</summary>
    public IReadOnlyList<Job> Selected => [.. pickable.Where(j => picked.Contains(j.Id))];

    public void Toggle(int id)
    {
        if (!CanPick(id)) return;
        if (!picked.Remove(id)) picked.Add(id);
        anchor = id;
    }

    /// <summary>A click that opens a job's detail still moves the place Shift extends from.</summary>
    public void Anchor(int id) => anchor = id;

    /// <summary>Picks from the anchor to <paramref name="id"/> over the rows as <paramref name="shown"/>; <paramref name="keep"/> (Ctrl) leaves the other picks.</summary>
    public void ExtendTo(int id, IReadOnlyList<int> shown, bool keep)
    {
        if (!CanPick(id)) return;
        var ids = shown.ToList();
        var to = ids.IndexOf(id);
        var from = anchor is { } start ? ids.IndexOf(start) : -1;
        if (from < 0) (from, anchor) = (to, id);
        if (!keep) picked.Clear();
        for (var at = Math.Min(from, to); at <= Math.Max(from, to); at++)
        {
            if (CanPick(ids[at])) picked.Add(ids[at]);
        }
    }

    public void Clear()
    {
        picked.Clear();
        anchor = null;
    }

    public void Remove(IEnumerable<int> ids) => picked.ExceptWith(ids);

    /// <summary>Go's refusal of this move for the first picked job it refuses; null when every picked job may move.</summary>
    public ActionState? Refusal(bool toFront) => Selected.Select(j => toFront ? j.Actions.Next : j.Actions.Last).FirstOrDefault(a => !a.Enabled);
}
