using AgentQueue.Core.Shell;
using Microsoft.UI.Xaml;

namespace AgentQueue;

/// <summary>
/// The last line of defence: an exception no handler expected is written to a log, shown, and ends the app after
/// removing its notification-area icon (a dead process would leave a ghost icon). It never continues in an unknown state.
/// </summary>
internal static class Fault
{
    private static int reporting;

    public static string LogPath { get; } =
        Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData), "AgentQueue", "app", "crash.log");

    /// <summary>The crashes as a report may carry them (<see cref="CrashLog"/>), beside the log, which keeps the whole text on this computer only.</summary>
    public static string ReportPath { get; } = Path.Combine(Path.GetDirectoryName(LogPath)!, "crash-report.jsonl");

    public static void Report(Exception error)
    {
        if (Interlocked.Exchange(ref reporting, 1) == 1) return;
        // A launch from here on is told the app is stopping, never handed to an app that has failed, and the lock stays until the process ends.
        var quitting = SingleInstance.IsQuitting;
        SingleInstance.BeginQuitting();
        try
        {
            Directory.CreateDirectory(Path.GetDirectoryName(LogPath)!);
            File.AppendAllText(LogPath, $"{DateTimeOffset.Now:O} {error}{Environment.NewLine}");
            File.AppendAllText(ReportPath, CrashLog.Line(DateTimeOffset.Now, AppBuild.Version, AppBuild.Number.ToString(System.Globalization.CultureInfo.InvariantCulture), error) + "\n");
        }
        catch (Exception logError) when (logError is IOException or UnauthorizedAccessException)
        {
            // The message below still carries the error; a log that cannot be written must not hide it.
        }
        // A quit is under way: its steps and its watchdog end the process, and a box here would hold it open.
        if (quitting) return;
        (Application.Current as App)?.Dispose();
        _ = NativeMessage.Show("Agent Queue stopped", $"{error.Message}{Environment.NewLine}{Environment.NewLine}Details: {LogPath}");
        Environment.Exit(1);
    }

    /// <summary>Writes a line about how a quit went (a step that failed or did not finish) to the crash log, and carries on.</summary>
    public static void Note(string line)
    {
        try
        {
            Directory.CreateDirectory(Path.GetDirectoryName(LogPath)!);
            File.AppendAllText(LogPath, $"{DateTimeOffset.Now:O} (handled) {line}{Environment.NewLine}");
        }
        catch (Exception logError) when (logError is IOException or UnauthorizedAccessException)
        {
            // A log that cannot be written changes nothing for the quit.
        }
    }

    /// <summary>Writes an exception the app has an answer to (a flyout that could not be built) to the crash log and carries on.</summary>
    public static void Log(Exception error)
    {
        try
        {
            Directory.CreateDirectory(Path.GetDirectoryName(LogPath)!);
            File.AppendAllText(LogPath, $"{DateTimeOffset.Now:O} (handled) {error}{Environment.NewLine}");
        }
        catch (Exception logError) when (logError is IOException or UnauthorizedAccessException)
        {
            // A log that cannot be written changes nothing for the person: the panel's click went to the window.
        }
    }

    /// <summary>Runs an event handler's async work; anything it does not handle itself ends the app visibly.</summary>
    public static async void Run(Func<Task> work)
    {
        try
        {
            await work();
        }
        catch (Exception error)
        {
            Report(error);
        }
    }
}
