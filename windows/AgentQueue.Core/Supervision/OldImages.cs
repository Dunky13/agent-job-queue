using System.Text.RegularExpressions;

namespace AgentQueue.Core.Supervision;

/// <summary>
/// The installer renames a running <c>agent-heavy.exe</c> or <c>agent-remote.exe</c> to <c>.old-&lt;UTC stamp&gt;&lt;digits&gt;.exe</c>
/// before it copies the new file (ADR 0015). The app removes those at launch once nothing runs them: Windows refuses to
/// delete a running image, so a file still in use stays for a later launch.
/// </summary>
public static partial class OldImages
{
    public static IReadOnlyList<string> Find(string directory) =>
        !Directory.Exists(directory) ? [] : [.. Directory.EnumerateFiles(directory).Where(path => Pattern().IsMatch(Path.GetFileName(path)))];

    /// <summary>
    /// Puts back a helper an installer killed between its renames and its copy left with no current file, only its renamed
    /// images: the newest of them (the installer names them <c>.old-&lt;yyyyMMddHHmmss&gt;&lt;digits&gt;</c> in UTC, so
    /// the largest name is the latest rename) is renamed back (ADR 0015). It is a rename and fast, so the app runs it
    /// before it starts the helpers. It reports the images that were put back, or kept because they are the only copy, and
    /// the reason when a move failed, so the app can say why a helper is still missing and try again.
    /// </summary>
    public static Restoration Restore(string directory)
    {
        var restored = new HashSet<string>(StringComparer.OrdinalIgnoreCase);
        string? error = null;
        foreach (var helper in new[] { "agent-heavy", "agent-remote" })
        {
            var current = Path.Combine(directory, helper + ".exe");
            if (File.Exists(current)) continue;
            if (Newest(directory, helper) is not { } newest) continue;
            try
            {
                File.Move(newest, current);
            }
            catch (Exception failure) when (failure is IOException or UnauthorizedAccessException)
            {
                // Not deleted either: it is the only copy.
                error ??= $"Could not put {Path.GetFileName(newest)} back as {helper}.exe: {failure.Message}";
            }
            restored.Add(newest);
        }
        return new Restoration(restored, error);
    }

    /// <summary>What <see cref="Restore"/> did: the images it put back or kept, and why a move failed, if one did.</summary>
    public sealed record Restoration(IReadOnlySet<string> Images, string? Error);

    /// <summary>
    /// Deletes every unused old image and returns how many were removed. It never moves anything, so it cannot race the
    /// restore the app runs before each start attempt, and it never deletes the newest image of a helper whose current file
    /// is missing: that image is the only copy, and <see cref="Restore"/> puts it back.
    /// </summary>
    public static int Clean(string directory)
    {
        var removed = 0;
        var only = new HashSet<string>(StringComparer.OrdinalIgnoreCase);
        foreach (var helper in new[] { "agent-heavy", "agent-remote" })
        {
            if (File.Exists(Path.Combine(directory, helper + ".exe"))) continue;
            if (Newest(directory, helper) is { } newest) only.Add(newest);
        }
        foreach (var path in Find(directory))
        {
            if (only.Contains(path)) continue;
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

    private static string? Newest(string directory, string helper) =>
        Find(directory)
            .Where(path => Path.GetFileName(path).StartsWith(helper + ".old-", StringComparison.OrdinalIgnoreCase))
            .OrderByDescending(Path.GetFileName, StringComparer.OrdinalIgnoreCase)
            .FirstOrDefault();

    [GeneratedRegex(@"^(agent-heavy|agent-remote)\.old-[A-Za-z0-9]+\.exe$", RegexOptions.IgnoreCase)]
    private static partial Regex Pattern();
}
