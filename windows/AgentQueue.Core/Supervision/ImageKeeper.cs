namespace AgentQueue.Core.Supervision;

/// <summary>
/// What the app does about the installer's renamed images (ADR 0015), always under the installer's mutex: before every
/// attempt to start the helpers it puts back a helper an installer left renamed and never copied, and the first time it also
/// deletes the old images that are left. One call does both under one lock, so the one-time cleanup can never take the lock
/// from the restore of the first attempt.
/// </summary>
public sealed class ImageKeeper(string directory, string lockName = InstallerLock.Name)
{
    private bool cleaned;

    /// <summary>
    /// Returns why a helper is missing and could not be put back, or null. An installer that holds the lock is such a reason
    /// when a helper file is missing: the restore did not run, and the next attempt tries again.
    /// </summary>
    public string? Prepare()
    {
        string? error = null;
        var ran = InstallerLock.Run(() =>
        {
            error = OldImages.Restore(directory).Error;
            if (cleaned) return;
            OldImages.Clean(directory);
            cleaned = true;
        }, lockName);
        if (ran) return error;
        foreach (var helper in new[] { "agent-heavy.exe", "agent-remote.exe" })
        {
            if (!File.Exists(Path.Combine(directory, helper)))
                return $"{helper} is missing and an installer is running, so it was not put back yet.";
        }
        return null;
    }
}
