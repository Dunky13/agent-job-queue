using System.Globalization;
using AgentQueue.Core.Contract;

namespace AgentQueue.Core.Shell;

/// <summary>
/// The words of the Mac's menu bar panel (<c>MenuBarPanelView</c>), and the check that they are still the Mac's: <c>PanelWordsTests</c> reads them from the
/// Swift source.
/// </summary>
public static class PanelWords
{
    public const string Title = "Agent Queue", Settings = "Settings", Running = "Running", Unavailable = "Unavailable", Idle = "Idle";
    public const string ShowWaiting = "Show the waiting jobs in Agent Queue", ShowFinished = "Show the finished jobs in Agent Queue";

    /// <summary>How many running jobs the panel lists before "N more running" (<c>runningLimit</c>).</summary>
    public const int RunningLimit = 5;

    public static string OpenJob(int id) => $"Open job #{id.ToString(CultureInfo.InvariantCulture)} in Agent Queue";
    public static string MoreRunning(int count) => $"{count.ToString(CultureInfo.InvariantCulture)} more running";
    public static string JobsWaiting(int count) => count == 1 ? "1 job waiting" : $"{count.ToString(CultureInfo.InvariantCulture)} jobs waiting";
    public static string FailedRecently(int count) => $"{count.ToString(CultureInfo.InvariantCulture)} failed recently";

    /// <summary>The queue could not be read: the title above the controller's own sentence, and what the panel shows meanwhile.</summary>
    public const string QueueUnavailable = "Queue unavailable", ConnectionInterrupted = "Connection interrupted", ShowingLast = "Showing the last received queue. Actions are disabled.";
}

/// <summary>
/// The helpers' startup line the window, the quick panel and the icon's menu show: "Starting…", a failure with Retry, or, while a quit waits for them, a line with
/// Stop waiting.
/// </summary>
public sealed record PanelStartup(string Line, bool CanRetry, bool CanStopWaiting = false)
{
    public const string Finishing = "Waiting for the helpers to finish…", Retry = "Retry", StopWaiting = "Stop waiting";

    /// <summary>The line's one button, if it has one.</summary>
    public string? Action => CanStopWaiting ? StopWaiting : CanRetry ? Retry : null;

    public static PanelStartup From(Supervision.Startup state, string message, bool canStopWaiting) =>
        canStopWaiting ? new(Finishing, CanRetry: false, CanStopWaiting: true)
        : new(state is Supervision.Startup.Starting or Supervision.Startup.Failed ? message : "", state == Supervision.Startup.Failed);
}

/// <summary>
/// What the quick panel says, decided from the status Go wrote and whether the last read failed: the same counts, the same top jobs and the same status words as the
/// Mac's panel (<c>QueueStatusPresentation</c>, <c>StatusPill</c>, <c>MenuBarPanelView</c>). The panel draws it and decides nothing.
/// </summary>
public sealed record PanelModel
{
    public required bool HasSnapshot { get; init; }

    /// <summary>The helpers' startup, while they start or could not.</summary>
    public PanelStartup? Startup { get; init; }

    /// <summary>The status pill's word, and whether it shows (a running queue needs none: the dot and "3 running" say it).</summary>
    public required string StatusWord { get; init; }
    public required bool ShowsStatusWord { get; init; }
    public required Tone StatusTone { get; init; }

    /// <summary>"1 running, 2 waiting", Go's own sentence; none while the read has failed or nothing was read yet.</summary>
    public string? ActiveText { get; init; }

    /// <summary>The scheduler's notes beside the status, as the one button that opens System; empty while the read has failed.</summary>
    public required IReadOnlyList<Note> Notes { get; init; }

    public string? ErrorTitle { get; init; }
    public string? ErrorMessage { get; init; }

    /// <summary>The line under a failure that left the last received queue showing.</summary>
    public string? ErrorNote { get; init; }

    /// <summary>The first <see cref="PanelWords.RunningLimit"/> running jobs, in Go's order.</summary>
    public required IReadOnlyList<Job> Running { get; init; }

    public required int MoreRunning { get; init; }

    /// <summary>Nothing runs and nothing waits: the panel shows the empty state with the command to copy.</summary>
    public required bool IsEmpty { get; init; }

    public int Waiting { get; init; }
    public int RecentFailures { get; init; }

    /// <summary>The notification-area icon's mark (the Mac's rule): attention while the queue cannot be read and while the scheduler has a pressure note.</summary>
    public required MarkState Icon { get; init; }

    /// <summary>What a screen reader hears when the panel opens: the Mac's status item label.</summary>
    public required string Announcement { get; init; }

    public static PanelModel From(Snapshot? snapshot, string? error, PanelStartup? startup = null)
    {
        var queue = snapshot?.Queue;
        var running = snapshot?.Jobs.Where(j => j.List == JobList.Running).ToList() ?? [];
        var waiting = snapshot?.Jobs.Count(j => j.List == JobList.Waiting) ?? 0;
        // A read that failed has no controller to say a word: it is Unavailable, in the critical tone.
        var failed = error is not null;
        var word = failed ? PanelWords.Unavailable : queue is null ? PanelWords.Idle : queue.StatusWord;
        var tone = failed ? Tone.Critical : queue?.Tone ?? Tone.Neutral;
        var notes = failed ? [] : snapshot?.Scheduler?.Notes ?? [];
        return new PanelModel
        {
            HasSnapshot = snapshot is not null,
            Startup = startup,
            StatusWord = word,
            ShowsStatusWord = failed || queue is null || queue.Mark != MarkState.Running,
            StatusTone = tone,
            ActiveText = failed ? null : queue?.ActiveText,
            Notes = notes,
            ErrorTitle = failed ? snapshot is null ? PanelWords.QueueUnavailable : PanelWords.ConnectionInterrupted : null,
            ErrorMessage = error,
            ErrorNote = failed && snapshot is not null ? PanelWords.ShowingLast : null,
            Running = [.. running.Take(PanelWords.RunningLimit)],
            MoreRunning = Math.Max(0, running.Count - PanelWords.RunningLimit),
            IsEmpty = snapshot is not null && running.Count == 0 && waiting == 0,
            Waiting = waiting,
            RecentFailures = queue?.RecentFailures ?? 0,
            Announcement = Announce(snapshot, error, startup),
            Icon = failed || notes.Count > 0 ? MarkState.Attention : queue?.Mark ?? MarkState.Idle,
        };
    }

    // The Mac's status item label ("Agent Queue, paused, 0 running, 2 waiting, ..., queue unavailable"), and while the helpers start or have failed the
    // startup line the icon's tooltip carries.
    private static string Announce(Snapshot? snapshot, string? error, PanelStartup? startup)
    {
        if (startup is not null) return $"{PanelWords.Title}, {startup.Line}";
        var running = snapshot?.Queue.Running ?? 0;
        var waiting = snapshot?.Queue.Waiting ?? 0;
        var mark = error is not null ? MarkState.Attention : snapshot?.Queue.Mark ?? MarkState.Idle;
        // An untrusted drain file keeps intake closed until someone removes it, so it needs attention and says so.
        var untrustedDrain = error is null && snapshot?.Queue.DrainError is not null;
        var state = mark is MarkState.Paused or MarkState.Draining || (mark == MarkState.Attention && untrustedDrain)
            ? (snapshot?.Queue.StatusWord.ToLowerInvariant() ?? "") + ", "
            : "";
        var pressure = error is null ? snapshot?.Scheduler?.Notes.Select(n => n.Text.ToLowerInvariant()) ?? [] : [];
        return string.Join(", ", [$"{PanelWords.Title}, {state}{running.ToString(CultureInfo.InvariantCulture)} running, {waiting.ToString(CultureInfo.InvariantCulture)} waiting", .. pressure])
            + (error is null ? "" : ", queue unavailable");
    }
}
