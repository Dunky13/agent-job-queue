using System.Text.RegularExpressions;

namespace AgentQueue.Core.Supervision;

/// <summary>
/// The installer renames a running <c>agent-heavy.exe</c> or <c>agent-remote.exe</c> to <c>.old-&lt;random&gt;.exe</c>
/// before it copies the new file (ADR 0015). The app removes those at launch once nothing runs them: Windows refuses to
/// delete a running image, so a file still in use stays for a later launch.
/// </summary>
public static partial class OldImages
{
    public static IReadOnlyList<string> Find(string directory) =>
        !Directory.Exists(directory) ? [] : [.. Directory.EnumerateFiles(directory).Where(path => Pattern().IsMatch(Path.GetFileName(path)))];

    /// <summary>Deletes every unused old image and returns how many were removed.</summary>
    public static int Clean(string directory)
    {
        var removed = 0;
        foreach (var path in Find(directory))
        {
            try
            {
                File.Delete(path);
                removed++;
            }
            catch (Exception error) when (error is IOException or UnauthorizedAccessException)
            {
                // Still running, or held by a scanner: it goes at a later launch.
            }
        }
        return removed;
    }

    [GeneratedRegex(@"^(agent-heavy|agent-remote)\.old-[A-Za-z0-9]+\.exe$", RegexOptions.IgnoreCase)]
    private static partial Regex Pattern();
}
