using AgentQueue.Core.Contract;

namespace AgentQueue.Core.Shell;

/// <summary>Why the button of a question about a job is off now (the Mac's <c>unavailability</c>): the job left, or Go no longer allows the action.</summary>
public static class OpenQuestion
{
    public const string JobLeft = "This job is no longer in the current queue. Return to the queue to see its latest status.";

    /// <summary>Null while the action is still Go's to allow; else the sentence to show, which is empty when Go gave no reason.</summary>
    public static string? Unavailable(Snapshot snapshot, int job, Func<JobActions, ActionState> action)
    {
        if (snapshot.Jobs.FirstOrDefault(j => j.Id == job) is not { } current) return JobLeft;
        var state = action(current.Actions);
        return state is { Visible: true, Enabled: true } ? null : state.Reason ?? "";
    }
}
