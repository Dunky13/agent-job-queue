using AgentQueue.Core.Cli;
using AgentQueue.Core.Shell;
using AgentQueue.Core.Supervision;
using AgentQueue.Supervision;
using AgentQueue.Status;
using AgentQueue.Flyouts;
using AgentQueue.Tray;
using AgentQueue.Updates;
using Microsoft.UI.Dispatching;
using Microsoft.UI.Xaml;

namespace AgentQueue;

public partial class App : Application, IDisposable
{
    private readonly StartupOptions options;
    private MainWindow? window;
    private TrayIcon? tray;
    private TrayFlyouts? flyouts;
    private QueueMonitor? monitor;
    private HelperSupervisor? supervisor;
    private bool disposed;
    private bool monitorStarted;
    private UpdateService? updates;
    private bool updatesRunning;
#if TEST_HOOKS
    private RecordedUpdates? recordedUpdates;
#endif
    // Before every start attempt, a helper a killed installer left renamed is put back, and the first time the old images
    // that remain are deleted, all under the installer's mutex; the supervisor says why a helper could not be put back and
    // tries again at its own pace (ADR 0015).
    private readonly ImageKeeper images = new(AppContext.BaseDirectory);

    public App()
    {
        InitializeComponent();
        // Nothing an event handler or a background task throws may end the app unseen, or leave a ghost icon behind.
        UnhandledException += (_, error) =>
        {
            error.Handled = true;
            Fault.Report(error.Exception);
        };
        AppDomain.CurrentDomain.UnhandledException += (_, error) => Fault.Report(error.ExceptionObject as Exception ?? new InvalidOperationException(error.ExceptionObject?.ToString()));
        TaskScheduler.UnobservedTaskException += (_, error) =>
        {
            error.SetObserved();
            Fault.Report(error.Exception);
        };
        try
        {
            options = StartupOptions.Parse(AgentQueue.Core.Shell.LaunchRequest.FromActivation(Environment.GetCommandLineArgs().Skip(1).ToList()).ToList());
        }
        catch (ArgumentException error)
        {
            // A window app has no console, so a bad command line is shown, then ends the launch.
            _ = NativeMessage.Show("Agent Queue", error.Message);
            Environment.Exit(2);
            throw;
        }
        // The installer or the uninstaller asks this app to quit, as its own Quit does (QuitCommand); the pipe answers only for the program installed beside it.
        var ui = DispatcherQueue.GetForCurrentThread();
        SingleInstance.AcceptQuit(() => ui.TryEnqueue(() => Fault.Run(() => QuitAsync(null))));
        Commands.LogPath = options.CommandLog;
        if (options.FixedNow is { } now) Clock.Now = () => now;
        // Captures pin the culture, so the dates and times of both platforms' screenshots read the same way.
        if (options.Culture is { } culture)
        {
            var pinned = System.Globalization.CultureInfo.GetCultureInfo(culture);
            System.Globalization.CultureInfo.DefaultThreadCurrentCulture = System.Globalization.CultureInfo.CurrentCulture = pinned;
            System.Globalization.CultureInfo.DefaultThreadCurrentUICulture = System.Globalization.CultureInfo.CurrentUICulture = pinned;
        }
        if (options.Theme is { } theme) RequestedTheme = theme == "dark" ? ApplicationTheme.Dark : ApplicationTheme.Light;
    }

    // The answer Windows gives about notifications, for a recorded run: one of its words, or its own answer on this machine ("live").
    private static Func<NotificationAnswer>? RecordedNotifications(string? name)
    {
        if (name is null) return null;
        if (name == "live") return WindowsNotifications.Read;
        var answer = Enum.Parse<NotificationAnswer>(name, ignoreCase: true);
        return () => answer;
    }

    protected override void OnLaunched(LaunchActivatedEventArgs args)
    {
        IQueueBackend backend = options.StatusFixture is { } fixture
            ? new FixtureBackend(fixture, options.AdviceFixture, options.SettingsFixture, options.AgentsFixture, options.AgentsUnavailable, options.PhoneFixture,
                RecordedNotifications(options.NotificationsFixture), options.AssistFixture, options.AssistAnswer, options.LearningCatalog, options.LearningDetail)
#if TEST_HOOKS
            : options.StartupFixture is not null ? new PendingBackend()
#endif
            : new CliBackend(new QueueClient(AppContext.BaseDirectory));
        monitor = new QueueMonitor(backend);
#if TEST_HOOKS
        if (options.SmokeReport is { } smoke)
        {
            // A frame cannot settle around a spinner that turns, so a run that is captured draws it still.
            Pages.AgentsPage.StillSpinner = true;
            Pages.UpdatesPage.StillBar = true;
            // The Phone access page's poll would read between a proof's steps; the proof reads by hand and checks the poll on its own.
            Pages.PhonePage.PollEnabled = false;
            if (options.AgentsJournal) TestJournal.Open(smoke + ".journal");
            if (backend is FixtureBackend recordedQueue)
            {
                recordedQueue.RefuseNextChange = options.AgentsRefuse;
                if (options.AgentsHold) HoldAgentChangesUntilReleased(recordedQueue, smoke + ".release");
            }
        }
#endif
        // The machine's own Run key, or in a test-hook build a recorded registry for the captures: a fixture run never reads or writes the real one.
#if TEST_HOOKS
        ILoginRegistry registry = options.LoginFixture is { } recordedState ? new RecordedLoginRegistry(recordedState, Environment.ProcessPath!) : new WindowsLoginRegistry();
#else
        var registry = new WindowsLoginRegistry();
#endif
        var login = new LoginItem(registry, Environment.ProcessPath ?? throw new InvalidOperationException("Windows did not say where this app runs from."));
        // The updater (ADR 0015): the recorded one for a capture of the About and updates page, else the real one. It starts once the helpers are up.
        var ui = DispatcherQueue.GetForCurrentThread();
#if TEST_HOOKS
        if (options.UpdatesFixture is { } recordedName) updates = (recordedUpdates = RecordedUpdates.Create(recordedName, ui)).Service;
#endif
        updates ??= UpdateService.Create(ui, () => supervisor?.Setup is { Kind: SetupKind.Attention or SetupKind.Stalled or SetupKind.Mismatch }, () => Fault.Run(() => QuitAsync(null)), () => { if (Volatile.Read(ref quitting) == 0) window?.ShowPage("updates"); });
        window = new MainWindow(monitor, options, login, updates);
        window.QuitRequested = () => Fault.Run(() => QuitAsync(null));
        // Once Go has recorded a phone-access change the page tells the helper supervisor, which starts or stops the service. A recorded run has no helpers: it notes the
        // request, so the launch check can see that it was made.
        window.HelpersPhoneAccess = on => supervisor is { } helpers ? helpers.SetPhoneAccessAsync(on) : Task.CompletedTask;
        tray = new TrayIcon(OnTrayCommand, () => window.RefreshIcon(), Fault.Report);
        tray.SetUpdate(updates.Lines);
        // Once the app is quitting no update line is offered: Install Update would start an install beside the quit.
        updates.Changed += () => tray?.SetUpdate(Volatile.Read(ref quitting) == 1 ? AgentQueue.Core.Updates.TrayUpdateLines.None : updates.Lines);
        // A left click on the icon opens the quick panel and a right click the themed menu; the window and the helpers' Retry are reached through the same commands as the menu's.
        flyouts = new TrayFlyouts(tray, monitor, new PanelActions(
            () => window.Reveal(), () => window.ShowSettings(), id => window.ShowJob(id), () => window.ShowPage("queue"), () => window.ShowPage("system"), () => OnTrayCommand(TrayCommand.Retry), () => OnTrayCommand(TrayCommand.InstallUpdate)), OnTrayCommand);
        var queue = DispatcherQueue.GetForCurrentThread();
        // A later launch's request, and any that waited while this one started, are served on this thread; the launch ends once it was.
        SingleInstance.AcceptRequests(request => Serve(queue, request));

        monitor.Changed += OnQueueChanged;
        // A sign-in launch is tray-only (the spec's Start at login row): no window until the icon, a second launch or Settings asks for one.
        if (options.Request.WantsWindow) window.Reveal();
        // --setup asks for the setup page itself; an ordinary start shows it only if Go finds something to ask.
        if (options.Request.Setup) window.RequestSetup();
        if (options.StatusFixture is null && options.StartupFixture is null)
        {
            if (options.Request.WantsWindow) window.ShowOverflowHintOnce();
            // The app owns its helpers through supervise under a lifeline; a fixture run has none to own. Before every start of supervise it asks Go
            // what setup has left to do (ADR 0014, decision 6): on Windows nothing, unless the installation is unsound or the previous version's daemon
            // is still exiting.
            var setup = new SetupCheck(new ProcessRunner(), Path.Combine(AppContext.BaseDirectory, "agent-heavy.exe"));
            supervisor = new HelperSupervisor(AppContext.BaseDirectory, AppBuild.Number, new WindowsSuperviseLauncher(), new ProcessRunner(), prepare: images.Prepare,
                setup: options.SkipSetupCheck ? null : setup.AskAsync);
            supervisor.Changed += () => queue.TryEnqueue(OnSupervisorChanged);
            Fault.Run(() => supervisor.StartAsync()); // off the UI thread inside: the restore, the build probe and the setup question start processes and read files
        }
        // With helpers to supervise, the first read waits for supervise to report Ready or Failed: before that no daemon
        // answers, and the read would only show a "Cannot load the queue" error under the Starting bar.
        if (supervisor is null) StartMonitor();
#if TEST_HOOKS
        // A recorded startup state for the screenshots: the same bar and menu line the real states show, with no helpers.
        if (options.StartupFixture is { } recorded) ShowRecordedStartup(recorded);
        // A recorded answer of `setup next` for the screenshots and the proof: the real parser and the real page, with no helpers.
        if (options.SetupFixture is { } recordedSetup) ShowRecordedSetup(recordedSetup);
#endif
#if TEST_HOOKS
        if (recordedUpdates is not null) Fault.Run(recordedUpdates.PrepareAsync);
        if (options.SmokeReport is not null) StartSmokeReport(queue);
#endif
    }

    /// <summary>Removes the notification-area icon and releases the single-instance handles; the app calls it before every exit.</summary>
    public void Dispose()
    {
        if (disposed) return;
        disposed = true;
#if TEST_HOOKS
        StopSmokeReport();
#endif
        if (monitor is not null) monitor.Changed -= OnQueueChanged;
        updates?.Dispose();
        tray?.Dispose();
        SingleInstance.Release();
        GC.SuppressFinalize(this);
    }

    private void OnTrayCommand(TrayCommand command)
    {
        switch (command)
        {
            case TrayCommand.OpenWindow:
                window?.Reveal();
                break;
            case TrayCommand.Settings:
                window?.ShowSettings();
                break;
            case TrayCommand.InstallUpdate:
                if (Volatile.Read(ref quitting) == 0) window?.ShowPage("updates");
                break;
            case TrayCommand.Retry:
                if (supervisor is { } retrying) Fault.Run(retrying.RetryAsync);
                break;
            case TrayCommand.Quit:
                Fault.Run(() => QuitAsync(null));
                break;
        }
    }

    private int quitting;

    // What a later launch asked for. --setup shows the setup page, and asks again, as the Mac's setup window does when it is opened.
    private Task<LaunchReply> Serve(DispatcherQueue queue, LaunchRequest request)
    {
        if (!request.WantsWindow) return Task.FromResult(LaunchReply.Served);
        var done = new TaskCompletionSource<LaunchReply>(TaskCreationOptions.RunContinuationsAsynchronously);
        var queued = queue.TryEnqueue(() =>
        {
            try
            {
                // Checked here, on the thread that shows the window: a request dispatched just before Quit must not bring it back.
                if (Volatile.Read(ref quitting) == 1) { done.SetResult(LaunchReply.Quitting); return; }
                if (request.Setup)
                {
                    flyouts?.Quiet(); // the setup page is the person's whole attention: the panel does not stay open over it
                    window!.RequestSetup();
                    if (supervisor is { } helpers) Fault.Run(helpers.CheckAgainAsync);
                }
                else if (request.Page is { } page) window!.ShowPage(page);
                else window!.Reveal();
                done.SetResult(LaunchReply.Served);
            }
            catch (Exception error)
            {
                done.SetException(error);
            }
        });
        if (!queued) done.SetResult(LaunchReply.Quitting);
        return done.Task;
    }

    // The helpers stop gracefully (supervise ends them, within its own bounds); running jobs are not the app's to stop. Quit
    // twice, or Quit from the menu and a hook, is one quit.
    private async Task QuitAsync(TimeSpan? grace)
    {
        if (Interlocked.Exchange(ref quitting, 1) == 1) return;
        tray?.SetUpdate(AgentQueue.Core.Updates.TrayUpdateLines.None); // no Install Update while quitting
        SingleInstance.BeginQuitting(); // a launch from here on is told so, and does not start a second app beside this one
        flyouts?.Stop(); // the panel and the menu close, and the icon opens nothing while the helpers stop
        // A harness that Ask agent started is ended with its whole tree and its private directory removed before anything else is: it is nobody's to keep.
        if (window is { } assisting) await assisting.QuitAssistAsync();
        // An update that is downloading or waiting for Go is cancelled, and the drain it began given back, while the daemon still answers; the update's own quit is left alone.
        if (updates is { } updating) await updating.Session.CancelForQuitAsync(TimeSpan.FromSeconds(20));
#if TEST_HOOKS
        var alive = supervisor is { } known ? RecordHelpers(known) : null; // as they stand at the moment of quitting
#endif
        if (supervisor is { } stopping)
        {
#if TEST_HOOKS
            RecordQuit(alive, await stopping.StopAsync(grace));
#else
            await stopping.StopAsync(grace);
#endif
        }
        Dispose();
        Exit();
    }

    // The helpers' startup: the tray menu's line and Retry, the window's bar, and the tooltip while they are not ready.
    private void OnSupervisorChanged()
    {
        if (supervisor is not { } helpers || tray is null) return;
        var failed = helpers.Startup == Startup.Failed;
        tray.SetStartup(helpers.Startup is Startup.Starting or Startup.Failed ? helpers.Message : "", failed);
        window?.ShowStartup(helpers.Startup, helpers.Message, helpers.RetryAsync);
        window?.ShowSetup(helpers.Setup, helpers.CheckAgainAsync, helpers.SuperviseProcessId != 0);
        if (helpers.Startup is Startup.Ready or Startup.Failed) StartMonitor();
        // Once the helpers are up, an update that finished releases its drain, and a check that is due runs.
        if (helpers.Startup == Startup.Ready && !updatesRunning)
        {
            updatesRunning = true;
            updates?.Start();
        }
        OnQueueChanged();
    }

    // Failed starts it too: an orphan daemon may still answer, and the error then says why the queue is unreachable.
    private void StartMonitor()
    {
        if (monitorStarted || monitor is null) return;
        monitorStarted = true;
        monitor.Start();
    }

    // The tooltip and the mark come from Go's words: the queue's mark, status word and count line.
    private void OnQueueChanged()
    {
        if (tray is null || monitor is null) return;
        if (supervisor is { Startup: Startup.Starting or Startup.Failed } starting)
            tray.Update(starting.Startup == Startup.Failed ? "attention" : "idle", $"Agent Queue, {starting.Message}");
        else if (monitor.Latest is { } snapshot)
            tray.Update(snapshot.Queue.Mark.ToString().ToLowerInvariant(), $"Agent Queue, {snapshot.Queue.StatusWord}. {snapshot.Queue.ActiveText}");
        else if (monitor.Error is not null)
            tray.Update("attention", "Agent Queue cannot reach the queue.");
    }
}
