namespace AgentQueue.Core.Supervision;

/// <summary>
/// The installer (WP12) owns this named mutex from before it renames the helpers' images until it has finished or rolled
/// back (ADR 0015), and the app takes it, with a zero-timeout wait, only around its restore of a missing helper and its one cleanup of
/// <c>.old-*</c> images (<see cref="ImageKeeper"/>). Both sides take the one mutex, so neither can start while the other is
/// inside: an aborted install renames the old images back, which a cleanup that raced it would have deleted. <c>Local\</c> is right for the per-user installer; an installer another session of the
/// same user runs is out of scope (ADR 0015).
/// </summary>
public static class InstallerLock
{
    public const string Name = @"Local\AgentQueue.Installer";

    /// <summary>Runs <paramref name="work"/> only if no installer holds the mutex, and says whether it ran.</summary>
    public static bool Run(Action work, string name = Name)
    {
        Mutex mutex;
        try
        {
            mutex = new Mutex(false, name);
        }
        catch (UnauthorizedAccessException)
        {
            return false; // owned by a process this one may not open: not ours to clean under
        }
        using (mutex)
        {
            bool taken;
            try
            {
                taken = mutex.WaitOne(0);
            }
            catch (AbandonedMutexException)
            {
                taken = true; // an installer that died holding it left nothing running
            }
            if (!taken) return false;
            try
            {
                work();
                return true;
            }
            finally
            {
                mutex.ReleaseMutex();
            }
        }
    }
}
