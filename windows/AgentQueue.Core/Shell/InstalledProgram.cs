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
    /// The path to show: <paramref name="path"/> after normalisation when it is one of the three programs in <paramref name="installDirectory"/> (the folder this app
    /// runs from), compared without regard to case, else null. A network path (UNC, in either slash) and a path with a quote are refused outright.
    /// </summary>
    public static string? Expected(string path, string installDirectory)
    {
        if (path.Length == 0 || path.StartsWith(@"\\", StringComparison.Ordinal) || path.StartsWith("//", StringComparison.Ordinal) || path.Contains('"') || !Path.IsPathFullyQualified(path)) return null;
        var full = Path.GetFullPath(path);
        var directory = Path.TrimEndingDirectorySeparator(Path.GetFullPath(installDirectory));
        var name = Names.FirstOrDefault(n => string.Equals(n, Path.GetFileName(full), StringComparison.OrdinalIgnoreCase));
        if (name is null || !string.Equals(Path.GetDirectoryName(full), directory, StringComparison.OrdinalIgnoreCase)) return null;
        return Path.Combine(directory, name);
    }
}
