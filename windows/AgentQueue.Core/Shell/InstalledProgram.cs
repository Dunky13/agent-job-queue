namespace AgentQueue.Core.Shell;

/// <summary>
/// The three programs the installer puts beside each other (<c>AgentQueue.exe</c>, <c>agent-heavy.exe</c>, <c>agent-remote.exe</c>). The setup page's Show
/// affected file reveals one of them and nothing else, whatever path an answer names, so a path that comes from outside the app can never be what Explorer is
/// pointed at.
/// </summary>
public static class InstalledProgram
{
    public static readonly IReadOnlyList<string> Names = ["AgentQueue.exe", "agent-heavy.exe", "agent-remote.exe"];

    /// <summary>
    /// The path to show: the program <paramref name="path"/> names, in <paramref name="installDirectory"/>, the folder this app runs from, when its name is one of the three,
    /// compared without regard to case; else null. Only the name is taken from the path: Go names a file by where it really is, and the app's own folder may be spelled through a
    /// junction, so the folder is never compared, and what is shown is always the app's own. A relative path, a network path (UNC, in either slash) and a path with a quote are
    /// refused outright.
    /// </summary>
    public static string? Expected(string path, string installDirectory)
    {
        if (path.Length == 0 || path.StartsWith(@"\\", StringComparison.Ordinal) || path.StartsWith("//", StringComparison.Ordinal) || path.Contains('"') || !Path.IsPathFullyQualified(path)) return null;
        var name = Names.FirstOrDefault(n => string.Equals(n, Path.GetFileName(Path.GetFullPath(path)), StringComparison.OrdinalIgnoreCase));
        return name is null ? null : Path.Combine(Path.TrimEndingDirectorySeparator(Path.GetFullPath(installDirectory)), name);
    }
}
