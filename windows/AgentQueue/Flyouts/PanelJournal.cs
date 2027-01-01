#if TEST_HOOKS
namespace AgentQueue.Flyouts;

/// <summary>
/// What the flyouts did, one line each, for the launch check to wait on (nothing outside the process can see a close, a choice or an action happen): <c>panel opened mouse</c>,
/// <c>panel action job 101</c>, <c>panel closed Escape</c>, <c>menu opened</c>, <c>menu closed chose Settings</c>. Written beside the report; a run that has no report writes nothing.
/// </summary>
internal static class PanelJournal
{
    private static readonly Lock Writing = new();
    private static string? path;

    public static void Open(string file) => path = file;

    // Locked: the slow supervise writes from the thread that stops the helpers.
    public static void Write(string line)
    {
        lock (Writing)
        {
            if (path is not null) File.AppendAllText(path, line + Environment.NewLine);
        }
    }
}
#endif
