namespace AgentQueue;

/// <summary>
/// The command line. Normal launches take none, and a release build refuses all of these. A test-hook build
/// (<c>-p:TestHooks=true</c>, which CI publishes) accepts them to drive CI: a status fixture instead of the controller, a
/// page, a theme and a confirmation to open for the screenshots, and a report file for the launch check. An
/// argument the app does not know is an error, never ignored.
/// </summary>
internal sealed record StartupOptions(string? StatusFixture, string? Page, string? Theme, string? Confirm, string? SmokeReport, bool Revisit, DateTimeOffset? FixedNow, bool AwaitStartup, string? StartupFixture, bool QuitWhenJobRuns, int? QuitGraceMilliseconds, bool OpenTrayMenu, int? OpenJob, string? Culture, int? WindowWidth, string? AdviceFixture, bool ProveSystem)
{
    public static StartupOptions Parse(IReadOnlyList<string> args)
    {
#if !TEST_HOOKS
        if (args.Count > 0) throw new ArgumentException($"{args[0]} is only accepted by a test-hook build.");
#endif
        bool revisit = false, proveSystem = false, awaitStartup = false, quitWhenJobRuns = false, openTrayMenu = false;
        int? quitGrace = null, openJob = null, windowWidth = null;
        DateTimeOffset? fixedNow = null;
        string? fixture = null, adviceFixture = null, startupFixture = null, page = null, theme = null, confirm = null, report = null, culture = null;
        for (var i = 0; i < args.Count; i++)
        {
            string Value() => i + 1 < args.Count ? args[++i] : throw new ArgumentException($"{args[i]} needs a value.");
            switch (args[i])
            {
                case "--status-fixture": fixture = Value(); break;
                case "--advice-fixture": adviceFixture = Value(); break;
                case "--page": page = Value(); break;
                case "--theme": theme = Value(); break;
                case "--confirm": confirm = Value(); break;
                case "--smoke-report": report = Value(); break;
                case "--revisit": revisit = true; break;
                case "--prove-system": proveSystem = true; break;
                case "--await-startup": awaitStartup = true; break;
                case "--startup-fixture": startupFixture = Value(); break;
                case "--quit-when-job-runs": quitWhenJobRuns = true; break;
                case "--quit-grace-ms": quitGrace = int.Parse(Value(), System.Globalization.CultureInfo.InvariantCulture); break;
                case "--open-tray-menu": openTrayMenu = true; break;
                case "--culture": culture = Value(); break;
                case "--window-width": windowWidth = int.Parse(Value(), System.Globalization.CultureInfo.InvariantCulture); break;
                case "--open-job": openJob = int.Parse(Value(), System.Globalization.CultureInfo.InvariantCulture); break;
                case "--fixed-now": fixedNow = DateTimeOffset.Parse(Value(), System.Globalization.CultureInfo.InvariantCulture); break;
                default: throw new ArgumentException($"Unknown argument {args[i]}.");
            }
        }
        if (page is not null && !AgentQueue.Core.Shell.AppDestination.All.Any(d => d.Id == page))
            throw new ArgumentException($"--page {page} is not a page: {string.Join(", ", AgentQueue.Core.Shell.AppDestination.All.Select(d => d.Id))}.");
        if (proveSystem && (page != "system" || fixture is null || adviceFixture is null)) throw new ArgumentException("--prove-system needs --page system, --status-fixture and --advice-fixture.");
        if (startupFixture is not (null or "starting" or "failed")) throw new ArgumentException("--startup-fixture is starting or failed.");
        if (theme is not (null or "light" or "dark")) throw new ArgumentException("--theme is light or dark.");
        if (confirm is not (null or "next" or "last" or "start" or "cancel")) throw new ArgumentException("--confirm is next, last, start or cancel.");
        return new StartupOptions(fixture, page, theme, confirm, report, revisit, fixedNow, awaitStartup, startupFixture, quitWhenJobRuns, quitGrace, openTrayMenu, openJob, culture is null ? null : System.Globalization.CultureInfo.GetCultureInfo(culture).Name, windowWidth, adviceFixture, proveSystem);
    }
}
