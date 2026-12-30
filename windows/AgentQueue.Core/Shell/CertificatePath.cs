namespace AgentQueue.Core.Shell;

/// <summary>
/// Where Go makes the phone-access certificate for this account: <c>%LOCALAPPDATA%\agent-heavy\state\remote\caddy\pki\authorities\local\root.crt</c> (<c>defaultStateDirectory</c>
/// and <c>remotePaths.certificate</c> in internal/remote). Show in Explorer shows that file and no other, whatever path a status names, so a path that comes from outside the
/// app can never be what Explorer is pointed at.
/// </summary>
public static class CertificatePath
{
    public static string Expected(string localAppData) =>
        Path.GetFullPath(Path.Combine(localAppData, "agent-heavy", "state", "remote", "caddy", "pki", "authorities", "local", "root.crt"));

    /// <summary>
    /// An exact match, after normalisation (full path, case-insensitive), with this account's Local AppData folder as it stands. A network path (UNC, in either slash) is refused
    /// outright: it could only match if Local AppData itself were one.
    /// </summary>
    public static bool IsTheCertificate(string path, string localAppData)
    {
        if (path.Length == 0 || path.StartsWith(@"\\", StringComparison.Ordinal) || path.StartsWith("//", StringComparison.Ordinal) || path.Contains('"') || !Path.IsPathFullyQualified(path)) return false;
        return string.Equals(Path.GetFullPath(path), Expected(localAppData), StringComparison.OrdinalIgnoreCase);
    }
}
