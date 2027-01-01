using AgentQueue.Core.Contract;

namespace AgentQueue.Core.Shell;

/// <summary>
/// What an open question says now (the Mac redraws it from the current job): Go's words for the action, which are the last ones when Go gives none any more, the job
/// they are about, and why the button is off, which is null while Go allows the action and empty when Go gave no reason.
/// </summary>
public sealed record Asked(Confirm? Words, Job? Job, string? Unavailable);

/// <summary>
/// Whether a click on an open question's action button counts. The question has a version, which goes up when what it says or allows changes; a press that began on
/// another version was meant for other words. A click with no press before it (a screen reader's activate) is about what is there now. Events only, no time:
/// WinUI raises IsEnabledChanged later, so turning the button off and on again does not drop a press.
/// </summary>
public sealed class QuestionPress
{
    private int shown;
    private int? began;

    public void Changed() => shown++;

    /// <summary>A pointer or a key went down on the question.</summary>
    public void Begins() => began = shown;

    public bool Counts()
    {
        var counts = began is null || began == shown;
        began = null;
        return counts;
    }
}

public static class OpenQuestion
{
    public const string JobLeft = "This job is no longer in the current queue. Return to the queue to see its latest status.";

    /// <summary>A question about a job. A job that carries the same number but was submitted as something else is not the one asked about.</summary>
    public static Asked About(Snapshot snapshot, Job asked, Func<JobActions, ActionState> action)
    {
        if (snapshot.Jobs.FirstOrDefault(j => j.Id == asked.Id) is not { } current || !Same(current, asked)) return new(null, asked, JobLeft);
        var state = action(current.Actions);
        return new(state.Confirm, current, Why(state));
    }

    /// <summary>A question about the queue itself.</summary>
    public static Asked About(Snapshot snapshot, Func<QueueActions, ActionState> action)
    {
        var state = snapshot.Queue.Actions is { } actions ? action(actions) : null;
        return new(state?.Confirm, null, state is null ? "" : Why(state));
    }

    private static string? Why(ActionState state) => state is { Visible: true, Enabled: true } ? null : state.Reason ?? "";

    private static bool Same(Job one, Job other) =>
        one.SubmittedAt == other.SubmittedAt && one.Kind == other.Kind && one.Command == other.Command && one.Directory == other.Directory;
}
