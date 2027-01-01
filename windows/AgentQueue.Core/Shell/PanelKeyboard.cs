namespace AgentQueue.Core.Shell;

/// <summary>Where the panel's keyboard can be taken to when a count goes.</summary>
public enum PanelStop { Waiting, Failed, Open }

/// <summary>
/// Where the keyboard goes when the control that holds it is about to go from the quick panel, decided before it goes (afterwards the framework has already chosen): the row of a
/// job that ended gives it to the row that takes its place, else the one before it, else Open Agent Queue; a row whose job is still listed keeps it; a count that goes gives it to the
/// other count, else Open Agent Queue; a count that stays keeps it.
/// </summary>
public static class PanelKeyboard
{
    /// <summary>The job whose row should hold the keyboard after the list changes, or null when no row is left (Open Agent Queue then).</summary>
    public static int? Row(IReadOnlyList<int> shown, int held, IReadOnlyCollection<int> listed)
    {
        if (listed.Contains(held)) return held;
        var at = shown.ToList().IndexOf(held);
        if (at < 0) return null;
        var after = shown.Skip(at + 1).Where(listed.Contains).Select(id => (int?)id).FirstOrDefault();
        return after ?? shown.Take(at).Where(listed.Contains).Select(id => (int?)id).LastOrDefault();
    }

    /// <summary>Where a count's keyboard goes once the counts are as they will be.</summary>
    public static PanelStop Count(PanelStop held, bool waiting, bool failed) => held switch
    {
        PanelStop.Waiting when waiting => PanelStop.Waiting,
        PanelStop.Waiting => failed ? PanelStop.Failed : PanelStop.Open,
        PanelStop.Failed when failed => PanelStop.Failed,
        PanelStop.Failed => waiting ? PanelStop.Waiting : PanelStop.Open,
        _ => PanelStop.Open,
    };
}
