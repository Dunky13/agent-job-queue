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

    /// <summary>
    /// Deletes every unused old image and returns how many were removed. An installer killed between its renames and its
    /// copy leaves a helper with no current file, only its renamed image: that newest image (the installer names them
    /// <c>.old-&lt;yyyyMMddHHmmss&gt;&lt;digits&gt;</c>, so the largest name is the latest rename) is renamed back instead
    /// of deleted, so the helper exists again (ADR 0015).
    /// </summary>
    public static int Clean(string directory)
    {
        var removed = 0;
        var restored = new HashSet<string>(StringComparer.OrdinalIgnoreCase);
        foreach (var helper in new[] { "agent-heavy", "agent-remote" })
        {
            var current = Path.Combine(directory, helper + ".exe");
            if (File.Exists(current)) continue;
            var newest = Find(directory)
                .Where(path => Path.GetFileName(path).StartsWith(helper + ".old-", StringComparison.OrdinalIgnoreCase))
                .OrderByDescending(Path.GetFileName, StringComparer.OrdinalIgnoreCase)
                .FirstOrDefault();
            if (newest is null) continue;
            try
            {
                File.Move(newest, current);
                restored.Add(newest);
            }
            catch (Exception error) when (error is IOException or UnauthorizedAccessException)
            {
                restored.Add(newest); // not deleted either: it is the only copy
            }
        }
        foreach (var path in Find(directory))
        {
            if (restored.Contains(path)) continue;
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
