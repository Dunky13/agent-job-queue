namespace AgentQueue;

/// <summary>
/// The command line. Normal launches take none but <c>--background</c>, which the sign-in entry carries (no window, only the notification-area
/// icon); a release build refuses every other argument. A test-hook build
/// (<c>-p:TestHooks=true</c>, which CI publishes) accepts them to drive CI: a status fixture instead of the controller, a
/// page, a theme and a confirmation to open for the screenshots, and a report file for the launch check. An
/// argument the app does not know is an error, never ignored.
/// </summary>
internal sealed record StartupOptions(string? StatusFixture, string? Page, string? Theme, string? Confirm, string? SmokeReport, bool Revisit, DateTimeOffset? FixedNow, bool AwaitStartup, string? StartupFixture, bool QuitWhenJobRuns, int? QuitGraceMilliseconds, bool OpenTrayMenu, int? OpenJob, string? Culture, int? WindowWidth, string? AdviceFixture, bool ProveSystem,
    bool Background, string? SettingsFixture, string? LoginFixture, bool ProveScheduling, bool ProveGeneral, string? AgentsFixture, bool ProveAgents,
    string? AgentsUnavailable, bool AgentsJournal, bool AgentsHold, string? AgentsRefuse, bool DebugPlaceholder)
{
    /// <summary>The argument of the sign-in entry (<see cref="AgentQueue.Core.Shell.LoginItem.Background"/>).</summary>
    public const string BackgroundFlag = AgentQueue.Core.Shell.LoginItem.Background;

    public static StartupOptions Parse(IReadOnlyList<string> args)
    {
#if !TEST_HOOKS
        if (args.FirstOrDefault(a => a != BackgroundFlag) is { } refused) throw new ArgumentException($"{refused} is only accepted by a test-hook build.");
#endif
        bool revisit = false, background = false, proveScheduling = false, proveGeneral = false, proveAgents = false, agentsJournal = false, agentsHold = false, debugPlaceholder = false, proveSystem = false, awaitStartup = false, quitWhenJobRuns = false, openTrayMenu = false;
        int? quitGrace = null, openJob = null, windowWidth = null;
        DateTimeOffset? fixedNow = null;
        string? fixture = null, agentsFixture = null, agentsUnavailable = null, agentsRefuse = null, settingsFixture = null, loginFixture = null, adviceFixture = null, startupFixture = null, page = null, theme = null, confirm = null, report = null, culture = null;
        for (var i = 0; i < args.Count; i++)
        {
            string Value() => i + 1 < args.Count ? args[++i] : throw new ArgumentException($"{args[i]} needs a value.");
            switch (args[i])
            {
                case "--status-fixture": fixture = Value(); break;
                case BackgroundFlag: background = true; break;
                case "--advice-fixture": adviceFixture = Value(); break;
                case "--settings-fixture": settingsFixture = Value(); break;
                case "--login-fixture": loginFixture = Value(); break;
                case "--prove-scheduling": proveScheduling = true; break;
                case "--prove-general": proveGeneral = true; break;
                case "--agents-fixture": agentsFixture = Value(); break;
                case "--prove-agents": proveAgents = true; break;
                case "--agents-unavailable": agentsUnavailable = Value(); break;
                case "--agents-journal": agentsJournal = true; break;
                case "--agents-hold": agentsHold = true; break;
                case "--agents-refuse": agentsRefuse = Value(); break;
                case "--debug-placeholder": debugPlaceholder = true; break;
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
        if (proveScheduling && (page != "scheduling" || fixture is null || settingsFixture is null)) throw new ArgumentException("--prove-scheduling needs --page scheduling, --status-fixture and --settings-fixture.");
        if (proveGeneral && (page != "general" || loginFixture is null || fixture is null)) throw new ArgumentException("--prove-general needs --page general, --status-fixture and --login-fixture.");
        if (agentsFixture is not null && page != "agents") throw new ArgumentException("--agents-fixture needs --page agents.");
        if ((agentsUnavailable is not null || agentsJournal || agentsHold || agentsRefuse is not null) && (page != "agents" || fixture is null)) throw new ArgumentException("--agents-unavailable, --agents-journal, --agents-hold and --agents-refuse need --page agents and --status-fixture.");
        if ((agentsJournal || agentsHold || agentsRefuse is not null) && (agentsFixture is null || report is null)) throw new ArgumentException("--agents-journal, --agents-hold and --agents-refuse need --agents-fixture and --smoke-report.");
        if (agentsUnavailable is not null && agentsFixture is not null) throw new ArgumentException("--agents-unavailable replaces --agents-fixture.");
        if (debugPlaceholder && page is null) throw new ArgumentException("--debug-placeholder needs --page.");
        if (proveAgents && (page != "agents" || fixture is null || agentsFixture is null)) throw new ArgumentException("--prove-agents needs --page agents, --status-fixture and --agents-fixture.");
        if (loginFixture is not (null or "enabled" or "notRegistered" or "turnedOff" or "different" or "notInstalled" or "unreadable")) throw new ArgumentException("--login-fixture is enabled, notRegistered, turnedOff, different, notInstalled or unreadable.");
        if (startupFixture is not (null or "starting" or "failed")) throw new ArgumentException("--startup-fixture is starting or failed.");
        if (theme is not (null or "light" or "dark")) throw new ArgumentException("--theme is light or dark.");
        if (confirm is not (null or "next" or "last" or "start" or "cancel")) throw new ArgumentException("--confirm is next, last, start or cancel.");
        return new StartupOptions(fixture, page, theme, confirm, report, revisit, fixedNow, awaitStartup, startupFixture, quitWhenJobRuns, quitGrace, openTrayMenu, openJob, culture is null ? null : System.Globalization.CultureInfo.GetCultureInfo(culture).Name, windowWidth, adviceFixture, proveSystem, background, settingsFixture, loginFixture, proveScheduling, proveGeneral, agentsFixture, proveAgents, agentsUnavailable, agentsJournal, agentsHold, agentsRefuse, debugPlaceholder);
    }
}
