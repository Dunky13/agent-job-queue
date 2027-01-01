namespace AgentQueue;

/// <summary>
/// The command line. Normal launches take the requests of <see cref="AgentQueue.Core.Shell.LaunchRequest"/> and no other option:
/// <c>--background</c>, which the sign-in entry carries (no window, only the notification-area icon), <c>--open-window</c>, <c>--page</c> and
/// <c>--setup</c>, which a second launch sends to the running app as well; a release build refuses every other argument. A test-hook build
/// (<c>-p:TestHooks=true</c>, which CI publishes) accepts them to drive CI: a status fixture instead of the controller, a
/// page, a theme and a confirmation to open for the screenshots, and a report file for the launch check. An
/// argument the app does not know is an error, never ignored.
/// </summary>
internal sealed record StartupOptions(string? StatusFixture, string? Page, string? Theme, string? Confirm, string? SmokeReport, bool Revisit, DateTimeOffset? FixedNow, bool AwaitStartup, string? StartupFixture, bool QuitWhenJobRuns, int? QuitGraceMilliseconds, bool OpenTrayMenu, int? OpenJob, string? Culture, int? WindowWidth, string? AdviceFixture, bool ProveSystem,
    bool Background, string? SettingsFixture, string? LoginFixture, bool ProveScheduling, bool ProveGeneral, bool Setup, bool OpenWindow, string? CommandLog,
    string? AgentsFixture, bool ProveAgents, string? AgentsUnavailable, bool AgentsJournal, bool AgentsHold, string? AgentsRefuse, bool DebugPlaceholder,
    string? PhoneFixture, string? NotificationsFixture, bool ProvePhone, bool ProvePermissions,
    string? AssistFixture, string? AssistAnswer, bool AssistOpen, bool AssistSend, bool ProveAssist,
    string? LearningCatalog, string? LearningDetail, string? SelectGroup, bool ProveLearning,
    string? SetupFixture, bool ProveSetup, bool SkipSetupCheck, bool OpenPanel, bool ProvePanel, bool PickWaiting, bool Journal, string? WindowState, bool SlowHelpers, string? CrashLog, bool PressReport, bool RefuseCopy, bool CrashBehindQuestion, bool PressReportProblem)
{
    /// <summary>What this launch asks of the app, which a second launch would send to a running one.</summary>
    public AgentQueue.Core.Shell.LaunchRequest Request => new(Page, Setup, OpenWindow, Background);

    /// <summary>The argument of the sign-in entry (<see cref="AgentQueue.Core.Shell.LoginItem.Background"/>).</summary>
    public const string BackgroundFlag = AgentQueue.Core.Shell.LoginItem.Background;

    public static StartupOptions Parse(IReadOnlyList<string> args)
    {
#if !TEST_HOOKS
        if (!AgentQueue.Core.Shell.LaunchRequest.TryParse(args, out _, out var refused)) throw new ArgumentException(refused);
#endif
        bool revisit = false, background = false, setup = false, openWindow = false, proveScheduling = false, proveGeneral = false, proveSetup = false, skipSetupCheck = false, openPanel = false, pickWaiting = false, journal = false, slowHelpers = false, provePanel = false, proveAgents = false, agentsJournal = false, agentsHold = false, debugPlaceholder = false, provePhone = false, provePermissions = false, assistOpen = false, assistSend = false, proveAssist = false, proveSystem = false, awaitStartup = false, quitWhenJobRuns = false, openTrayMenu = false;
        int? quitGrace = null, openJob = null, windowWidth = null;
        DateTimeOffset? fixedNow = null;
        string? setupFixture = null, assistFixture = null, assistAnswer = null, phoneFixture = null, notificationsFixture = null, commandLog = null, fixture = null, agentsFixture = null, agentsUnavailable = null, agentsRefuse = null, settingsFixture = null, loginFixture = null, adviceFixture = null, startupFixture = null, page = null, theme = null, confirm = null, report = null, culture = null;
        string? learningCatalog = null, learningDetail = null, selectGroup = null;
        var proveLearning = false;
        string? windowState = null, crashLog = null;
        bool pressReport = false, refuseCopy = false, crashBehindQuestion = false, pressReportProblem = false;
        for (var i = 0; i < args.Count; i++)
        {
            string Value() => i + 1 < args.Count ? args[++i] : throw new ArgumentException($"{args[i]} needs a value.");
            switch (args[i])
            {
                case "--status-fixture": fixture = Value(); break;
                case BackgroundFlag: background = true; break;
                case AgentQueue.Core.Shell.LaunchRequest.SetupFlag: setup = true; break;
                case AgentQueue.Core.Shell.LaunchRequest.OpenWindowFlag: openWindow = true; break;
                case "--command-log": commandLog = Value(); break;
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
                case "--phone-fixture": phoneFixture = Value(); break;
                case "--notifications-fixture": notificationsFixture = Value(); break;
                case "--prove-phone": provePhone = true; break;
                case "--prove-permissions": provePermissions = true; break;
                case "--setup-fixture": setupFixture = Value(); break;
                case "--prove-setup": proveSetup = true; break;
                case "--pick-waiting": pickWaiting = true; break;
                case "--journal": journal = true; break;
                case "--slow-helpers": slowHelpers = true; break;
                case "--skip-setup-check": skipSetupCheck = true; break;
                case "--assist-fixture": assistFixture = Value(); break;
                case "--assist-answer": assistAnswer = Value(); break;
                case "--assist-open": assistOpen = true; break;
                case "--assist-send": assistSend = true; break;
                case "--prove-assist": proveAssist = true; break;
                case "--learning-catalog": learningCatalog = Value(); break;
                case "--learning-detail": learningDetail = Value(); break;
                case "--select-group": selectGroup = Value(); break;
                case "--prove-learning": proveLearning = true; break;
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
                case "--open-panel": openPanel = true; break;
                case "--prove-panel": provePanel = true; break;
                case "--culture": culture = Value(); break;
                case "--window-state": windowState = Value(); break;
                case "--crash-log": crashLog = Value(); break;
                case "--press-report": pressReport = true; break;
                case "--refuse-copy": refuseCopy = true; break;
                case "--crash-behind-question": crashBehindQuestion = true; break;
                case "--press-report-problem": pressReportProblem = true; break;
                case "--window-width": windowWidth = int.Parse(Value(), System.Globalization.CultureInfo.InvariantCulture); break;
                case "--open-job": openJob = int.Parse(Value(), System.Globalization.CultureInfo.InvariantCulture); break;
                case "--fixed-now": fixedNow = DateTimeOffset.Parse(Value(), System.Globalization.CultureInfo.InvariantCulture); break;
                default: throw new ArgumentException($"Unknown argument {args[i]}.");
            }
        }
        // The side files a test-hook run writes beside the report are named from it: one absolute path, so a relative one cannot send them elsewhere.
        if (report is not null) report = Path.GetFullPath(report);
        // --page names a page by its title, as on Linux; from here on Page is the page's id. The request part is then checked by the parser a running app uses.
        if (page is not null)
        {
            if (!AgentQueue.Core.Shell.LaunchRequest.TryPageId(page, out var id)) throw new ArgumentException($"--page {page} is not a page: {string.Join(", ", AgentQueue.Core.Shell.AppDestination.All.Select(d => d.Title))}.");
            page = id;
        }
        if (!AgentQueue.Core.Shell.LaunchRequest.TryFromWire(new AgentQueue.Core.Shell.LaunchRequest(page, setup, openWindow, background).ToWire(), out _, out var refusal)) throw new ArgumentException(refusal);
        if (proveSystem && (page != "system" || fixture is null || adviceFixture is null)) throw new ArgumentException("--prove-system needs --page System, --status-fixture and --advice-fixture.");
        if (proveScheduling && (page != "scheduling" || fixture is null || settingsFixture is null)) throw new ArgumentException("--prove-scheduling needs --page Scheduling, --status-fixture and --settings-fixture.");
        if (proveGeneral && (page != "general" || loginFixture is null || fixture is null)) throw new ArgumentException("--prove-general needs --page General, --status-fixture and --login-fixture.");
        if (agentsFixture is not null && page != "agents") throw new ArgumentException("--agents-fixture needs --page Agents.");
        if ((agentsUnavailable is not null || agentsJournal || agentsHold || agentsRefuse is not null) && (page != "agents" || fixture is null)) throw new ArgumentException("--agents-unavailable, --agents-journal, --agents-hold and --agents-refuse need --page Agents and --status-fixture.");
        if ((agentsJournal || agentsHold || agentsRefuse is not null) && (agentsFixture is null || report is null)) throw new ArgumentException("--agents-journal, --agents-hold and --agents-refuse need --agents-fixture and --smoke-report.");
        if (slowHelpers && (fixture is null || report is null)) throw new ArgumentException("--slow-helpers needs --status-fixture and --smoke-report.");
        if (journal && (fixture is null || report is null)) throw new ArgumentException("--journal needs --status-fixture and --smoke-report.");
        if (agentsUnavailable is not null && agentsFixture is not null) throw new ArgumentException("--agents-unavailable replaces --agents-fixture.");
        if (debugPlaceholder && page is null) throw new ArgumentException("--debug-placeholder needs --page.");
        if (proveAgents && (page != "agents" || fixture is null || agentsFixture is null)) throw new ArgumentException("--prove-agents needs --page Agents, --status-fixture and --agents-fixture.");
        if (phoneFixture is not null && (page is not ("phoneAccess" or "permissions") || fixture is null)) throw new ArgumentException("--phone-fixture needs --page Phone access or Permissions and --status-fixture.");
        if (notificationsFixture is not null && (page != "permissions" || fixture is null)) throw new ArgumentException("--notifications-fixture needs --page Permissions and --status-fixture.");
        if (notificationsFixture is not (null or "available" or "offForApp" or "offForUser" or "offByPolicy" or "notAvailable" or "unknown" or "live")) throw new ArgumentException("--notifications-fixture is available, offForApp, offForUser, offByPolicy, notAvailable, unknown or live (Windows' own answer on this machine).");
        if (provePhone && (page != "phoneAccess" || fixture is null || phoneFixture is null || report is null)) throw new ArgumentException("--prove-phone needs --page Phone access, --status-fixture, --phone-fixture and --smoke-report.");
        if (provePermissions && (page != "permissions" || fixture is null || phoneFixture is null || notificationsFixture is null || report is null)) throw new ArgumentException("--prove-permissions needs --page Permissions, --status-fixture, --phone-fixture, --notifications-fixture and --smoke-report.");
        if (setupFixture is not null && fixture is null) throw new ArgumentException("--setup-fixture needs --status-fixture.");
        if (proveSetup && (setupFixture is null || report is null)) throw new ArgumentException("--prove-setup needs --setup-fixture and --smoke-report.");
        if (skipSetupCheck && (fixture is not null || startupFixture is not null || setupFixture is not null)) throw new ArgumentException("--skip-setup-check is for a run with real helpers only.");
        if (assistFixture is not null && (page != "system" || fixture is null)) throw new ArgumentException("--assist-fixture needs --page System and --status-fixture.");
        if (assistAnswer is not null && assistFixture is null) throw new ArgumentException("--assist-answer needs --assist-fixture.");
        if (assistOpen && assistFixture is null) throw new ArgumentException("--assist-open needs --assist-fixture.");
        if (assistSend && (!assistOpen || assistAnswer is null)) throw new ArgumentException("--assist-send needs --assist-open and --assist-answer.");
        if (proveAssist && (!assistOpen || assistAnswer is null || report is null)) throw new ArgumentException("--prove-assist needs --assist-open, --assist-answer and --smoke-report.");
        if ((learningCatalog is null) != (learningDetail is null) || (learningCatalog is not null && (page != "learning" || fixture is null))) throw new ArgumentException("--learning-catalog and --learning-detail go together and need --page Learning and --status-fixture.");
        if (selectGroup is not null && learningCatalog is null) throw new ArgumentException("--select-group needs --learning-catalog.");
        if (proveLearning && (learningCatalog is null || report is null)) throw new ArgumentException("--prove-learning needs --learning-catalog, --learning-detail and --smoke-report.");
        if ((openPanel || provePanel) && report is null) throw new ArgumentException("--open-panel and --prove-panel need --smoke-report.");
        if (loginFixture is not (null or "enabled" or "notRegistered" or "turnedOff" or "different" or "notInstalled" or "unreadable")) throw new ArgumentException("--login-fixture is enabled, notRegistered, turnedOff, different, notInstalled or unreadable.");
        if (startupFixture is not (null or "starting" or "failed" or "stopping")) throw new ArgumentException("--startup-fixture is starting, failed or stopping.");
        if (theme is not (null or "light" or "dark")) throw new ArgumentException("--theme is light or dark.");
        if (confirm is not (null or "next" or "last" or "start" or "cancel")) throw new ArgumentException("--confirm is next, last, start or cancel.");
        if (windowState is not null && fixture is null) throw new ArgumentException("--window-state needs --status-fixture.");
        if (crashLog is not null && fixture is null) throw new ArgumentException("--crash-log needs --status-fixture.");
        if (pressReport && crashLog is null) throw new ArgumentException("--press-report needs --crash-log.");
        if ((refuseCopy || crashBehindQuestion) && crashLog is null) throw new ArgumentException("--refuse-copy and --crash-behind-question need --crash-log.");
        if (pressReportProblem && (page != "updates" || fixture is null)) throw new ArgumentException("--press-report-problem needs --page About and updates and --status-fixture.");
        return new StartupOptions(fixture, page, theme, confirm, report, revisit, fixedNow, awaitStartup, startupFixture, quitWhenJobRuns, quitGrace, openTrayMenu, openJob, culture is null ? null : System.Globalization.CultureInfo.GetCultureInfo(culture).Name, windowWidth, adviceFixture, proveSystem, background, settingsFixture, loginFixture, proveScheduling, proveGeneral, setup, openWindow, commandLog, agentsFixture, proveAgents, agentsUnavailable, agentsJournal, agentsHold, agentsRefuse, debugPlaceholder, phoneFixture, notificationsFixture, provePhone, provePermissions, assistFixture, assistAnswer, assistOpen, assistSend, proveAssist,
            learningCatalog, learningDetail, selectGroup, proveLearning, setupFixture, proveSetup, skipSetupCheck, openPanel, provePanel, pickWaiting, journal, windowState, slowHelpers, crashLog, pressReport, refuseCopy, crashBehindQuestion, pressReportProblem);
    }
}
