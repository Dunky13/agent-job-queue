using System.Globalization;

namespace AgentQueue.Core.Shell;

/// <summary>
/// The words of the Queue rows, sections and empty states as the Mac writes them. <c>native/tests/fixtures/ui-copy.json</c> (<c>queueRows</c>)
/// is the shared record; the tests compare these against it, so the three apps cannot drift apart.
/// </summary>
public static class RowWords
{
    public const string RunNext = "Run next", StartNow = "Start now", Cancel = "Cancel", OpenLog = "Open log";
    public const string ShowDetails = "Show details", OpenLearning = "Open learned workload", MoveToEnd = "Move to end";
    public const string StartNowMenu = "Start now…", CancelMenu = "Cancel job…";
    // Pause and Resume are the Windows app's own words: the Mac and Linux rows do not offer them (the shared record has none).
    public const string Pause = "Pause", Resume = "Resume", PauseMenu = "Pause job", ResumeMenu = "Resume job";
    public const string Snippet = "agent-heavy run -- <command>", CopyCommand = "Copy command";

    /// <summary>The row's buttons' accessible names ("Run job 3 next").</summary>
    public static string RunNextName(int id) => $"Run job {id.ToString(CultureInfo.InvariantCulture)} next";
    public static string StartNowName(int id) => $"Start job {id.ToString(CultureInfo.InvariantCulture)} now";
    public static string CancelName(int id) => $"Cancel job {id.ToString(CultureInfo.InvariantCulture)}";
    public static string PauseName(int id) => $"Pause job {id.ToString(CultureInfo.InvariantCulture)}";
    public static string ResumeName(int id) => $"Resume job {id.ToString(CultureInfo.InvariantCulture)}";
    public static string OpenLogName(int id) => $"Open the log of job {id.ToString(CultureInfo.InvariantCulture)}";
    public static string RowHelp(int id) => $"Show details and output for job #{id.ToString(CultureInfo.InvariantCulture)}";
    public static string Position(int position) => $"Position {position.ToString(CultureInfo.InvariantCulture)}";

    /// <summary>The context menu, in order.</summary>
    public static readonly IReadOnlyList<string> Menu = [ShowDetails, OpenLearning, OpenLog, RunNext, MoveToEnd, StartNowMenu, CancelMenu];

    public static readonly (string Title, string Subtitle) Running = ("Running", ""), Waiting = ("Waiting", "In start order"), Finished = ("Finished", "Newest first");

    public static readonly (string Title, string Body) Paused = ("Queue paused", "Resume the queue to start waiting jobs."),
        Idle = ("Nothing running", "Agents add heavy commands by running them through the queue:"),
        WaitingOnly = ("Nothing running", "Waiting jobs start when the queue has room."),
        NoWaiting = ("Nothing waiting", "Jobs wait here while the queue is full or paused."),
        NoFinished = ("Nothing finished yet", "Jobs appear here with their outcome once they end.");
}
