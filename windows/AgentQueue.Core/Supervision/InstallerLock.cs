namespace AgentQueue.Core.Supervision;

/// <summary>
/// The installer (WP12) holds this named mutex from before it renames the helpers' images until it has finished or
/// rolled back (ADR 0015). The app does not delete <c>.old-*</c> images while it exists, because an aborted install
/// renames them back.
/// </summary>
public static class InstallerLock
{
    public const string Name = @"Local\AgentQueue.Installer";

    public static bool IsHeld(string name = Name)
    {
        if (!Mutex.TryOpenExisting(name, out var existing)) return false;
        existing.Dispose();
        return true;
    }
}
