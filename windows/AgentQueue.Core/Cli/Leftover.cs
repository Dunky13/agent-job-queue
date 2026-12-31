namespace AgentQueue.Core.Cli;

/// <summary>
/// Where a private directory that could not be removed is said, because nothing else is looking: the harness ran under a person's own account in their temporary folder, and
/// what it left is theirs to see. One line per directory, beside the app's crash log.
/// </summary>
internal static class Leftover
{
    public static string LogPath { get; } = Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData), "AgentQueue", "app", "assist-leftovers.log");

    public static void Note(string directory, string why, string? log = null)
    {
        try
        {
            var path = log ?? LogPath;
            Directory.CreateDirectory(Path.GetDirectoryName(path)!);
            File.AppendAllText(path, $"{DateTimeOffset.Now:O} {directory} was left behind: {why}.{Environment.NewLine}");
        }
        catch (Exception error) when (error is IOException or UnauthorizedAccessException)
        {
            // A log that cannot be written has nothing more to say; the run's own result is not changed by it.
        }
    }
}
