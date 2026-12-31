namespace AgentQueue.Flyouts;

/// <summary>
/// The launch check's own switches for the quick panel and the icon menu (a test-hook build only; a release build refuses every argument it does not know):
/// <c>--open-panel</c> opens the panel as a click on the icon would, once the first report is written, and <c>--prove-panel</c> runs the proof of both flyouts in the process
/// before it is. They are read apart from <c>StartupOptions</c>, which only has to know their names.
/// </summary>
internal static class PanelOptions
{
    public const string OpenFlag = "--open-panel", ProveFlag = "--prove-panel";

    public static bool Open { get; } = Environment.GetCommandLineArgs().Contains(OpenFlag);

    public static bool Prove { get; } = Environment.GetCommandLineArgs().Contains(ProveFlag);
}

#if TEST_HOOKS
/// <summary>
/// What the flyouts did, one line each, for the launch check to wait on (nothing outside the process can see a close or a choice happen): <c>panel opened mouse</c>,
/// <c>panel closed Escape</c>, <c>menu opened</c>, <c>menu closed chose Settings</c>. Written beside the report; a run that has no report writes nothing.
/// </summary>
internal static class PanelJournal
{
    private static string? path;

    public static void Open(string file) => path = file;

    public static void Write(string line)
    {
        if (path is not null) File.AppendAllText(path, line + Environment.NewLine);
    }
}
#endif
