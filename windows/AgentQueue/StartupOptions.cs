namespace AgentQueue;

/// <summary>
/// The command line. Normal launches take none. The rest drive CI: a status fixture instead of the controller, a
/// page, a theme and a confirmation to open for the screenshots, and a report file for the launch check. An
/// argument the app does not know is an error, never ignored.
/// </summary>
internal sealed record StartupOptions(string? StatusFixture, string? Page, string? Theme, string? Confirm, string? SmokeReport)
{
    public static StartupOptions Parse(IReadOnlyList<string> args)
    {
        string? fixture = null, page = null, theme = null, confirm = null, report = null;
        for (var i = 0; i < args.Count; i++)
        {
            string Value() => i + 1 < args.Count ? args[++i] : throw new ArgumentException($"{args[i]} needs a value.");
            switch (args[i])
            {
                case "--status-fixture": fixture = Value(); break;
                case "--page": page = Value(); break;
                case "--theme": theme = Value(); break;
                case "--confirm": confirm = Value(); break;
                case "--smoke-report": report = Value(); break;
                default: throw new ArgumentException($"Unknown argument {args[i]}.");
            }
        }
        if (theme is not (null or "light" or "dark")) throw new ArgumentException("--theme is light or dark.");
        if (confirm is not (null or "next" or "last" or "start" or "cancel")) throw new ArgumentException("--confirm is next, last, start or cancel.");
        return new StartupOptions(fixture, page, theme, confirm, report);
    }
}
