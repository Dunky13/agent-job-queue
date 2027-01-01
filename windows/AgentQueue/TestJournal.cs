#if TEST_HOOKS
namespace AgentQueue;

/// <summary>
/// What the launch check reads while the app runs: one line for each command the recorded controller received, each change the Agents page finished and
/// each sentence the app said to a screen reader. Nothing outside the process can listen to those, and the script waits on this file (never a fixed time).
/// It exists only in a run that asks for it (<c>--agents-journal</c>, or <c>--journal</c> on any page).
/// </summary>
internal static class TestJournal
{
    private static string? path;

    public static void Open(string file) => path = file;

    public static void Write(string line)
    {
        if (path is not null) File.AppendAllText(path, line + Environment.NewLine);
    }
}
#endif
