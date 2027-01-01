using AgentQueue.Core.Cli;
using AgentQueue.Core.Shell;
using AgentQueue.Core.Supervision;
using AgentQueue.Supervision;
using AgentQueue.Status;
using AgentQueue.Flyouts;
using AgentQueue.Tray;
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
            options = StartupOptions.Parse(Environment.GetCommandLineArgs().Skip(1).ToList());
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
            // The Phone access page's poll would read between a proof's steps; the proof reads by hand and checks the poll on its own.
            Pages.PhonePage.PollEnabled = false;
            if (options.AgentsJournal || options.Journal) TestJournal.Open(smoke + ".journal");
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
        window = new MainWindow(monitor, options, login);
        window.QuitRequested = () => Fault.Run(() => QuitAsync(null));
        // Once Go has recorded a phone-access change the page tells the helper supervisor, which starts or stops the service. A recorded run has no helpers: it notes the
        // request, so the launch check can see that it was made.
        window.HelpersPhoneAccess = on => supervisor is { } helpers ? helpers.SetPhoneAccessAsync(on) : Task.CompletedTask;
        tray = new TrayIcon(OnTrayCommand, () => window.RefreshIcon(), Fault.Report);
        // A left click on the icon opens the quick panel and a right click the themed menu; the window and the helpers' Retry are reached through the same commands as the menu's.
        flyouts = new TrayFlyouts(tray, monitor, new PanelActions(
            () => window.Reveal(), () => window.ShowSettings(), id => window.ShowJob(id), () => window.ShowFinished(), () => window.ShowPage("system"), () => OnTrayCommand(TrayCommand.Retry), () => OnTrayCommand(TrayCommand.StopWaiting)), OnTrayCommand);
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
                setup: options.SkipSetupCheck ? null : setup.AskAsync, exists: File.Exists);
            supervisor.Changed += () => queue.TryEnqueue(OnSupervisorChanged);
            Fault.Run(() => supervisor.StartAsync()); // off the UI thread inside: the restore, the build probe and the setup question start processes and read files
        }
#if TEST_HOOKS
        if (options.SlowHelpers)
        {
            var slow = new SlowStopSupervise();
            supervisor = new HelperSupervisor(AppContext.BaseDirectory, AppBuild.Number, slow, slow);
            supervisor.Changed += () => queue.TryEnqueue(OnSupervisorChanged);
            Fault.Run(() => supervisor.StartAsync());
        }
#endif
        // With helpers to supervise, the first read waits for supervise to report Ready or Failed: before that no daemon
        // answers, and the read would only show a "Cannot load the queue" error under the Starting bar.
        if (supervisor is null) StartMonitor();
#if TEST_HOOKS
        // A recorded startup state for the screenshots: the same bar and menu line the real states show, with no helpers.
        if (options.StartupFixture is { } recorded) ShowRecordedStartup(recorded);
        // A recorded answer of `setup next` for the screenshots and the proof: the real parser and the real page, with no helpers.
        if (options.SetupFixture is { } recordedSetup) ShowRecordedSetup(recordedSetup);
        if (options.RefuseCopy && backend.Desktop is RecordingDesktop refusing) refusing.RefuseCopy = "The clipboard is in use.";
#endif
        // With no helpers there is no setup question to wait for; with them, their first Ready or Failed has its answer (OnSupervisorChanged).
        if (supervisor is null) window.StartupSettled();
#if TEST_HOOKS
        if (options.SmokeReport is not null) StartSmokeReport(queue);
#endif
    }

    /// <summary>Removes the notification-area icon; the app calls it before every exit. The single-instance lock is given up last, when the process ends.</summary>
    public void Dispose()
    {
        if (disposed) return;
        disposed = true;
#if TEST_HOOKS
        StopSmokeReport();
#endif
        if (monitor is not null) monitor.Changed -= OnQueueChanged;
        tray?.Dispose();
        GC.SuppressFinalize(this);
    }

    private void OnTrayCommand(TrayCommand command)
    {
        // A quit takes nothing but Stop waiting, also from the fallback of a panel that could not open.
        if (Volatile.Read(ref quitting) == 1 && command != TrayCommand.StopWaiting) return;
        switch (command)
        {
            case TrayCommand.OpenWindow:
                window?.Reveal();
                break;
            case TrayCommand.Settings:
                window?.ShowSettings();
                break;
            case TrayCommand.Report:
                window?.ReportProblem();
                break;
            case TrayCommand.Retry:
                if (supervisor is { } retrying) Fault.Run(retrying.RetryAsync);
                break;
            case TrayCommand.StopWaiting:
                if (supervisor is { } finishing) Fault.Run(finishing.StopWaitingAsync);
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

    // Every way the quit can go ends the process (QuitSteps). The helpers are asked to stop first, off the UI thread, so a UI thread that blocks later cannot keep them from being asked;
    // they stop gracefully (supervise ends them, within its own bounds), and running jobs are not the app's to stop. Quit twice, or Quit from the menu and a hook, is one quit. The
    // single-instance lock goes with the process, so no second app can start beside one that is still alive; the process is ended by Exit, and by a watchdog if Exit does not do it.
    private static readonly TimeSpan QuitBudget = TimeSpan.FromMinutes(2), ExitGrace = TimeSpan.FromSeconds(10), AssistStep = TimeSpan.FromSeconds(20);

    private Task<StopOutcome>? helpersStopping;

    private async Task QuitAsync(TimeSpan? grace)
    {
        if (Interlocked.Exchange(ref quitting, 1) == 1) return;
        window?.StopAsking();
        SingleInstance.BeginQuitting(); // a launch from here on is told so, and does not start a second app beside this one
#if TEST_HOOKS
        var alive = supervisor is { } known ? RecordHelpers(known) : null; // as they stand at the moment of quitting
#endif
        if (supervisor is { } stopping) helpersStopping = Task.Run(() => stopping.StopAsync(grace));
        // Over every step together: a UI thread that is stuck in one cannot keep the process alive past this. The helpers were asked first, and are given their own grace.
        QuitSteps.EndsProcess(QuitBudget, () => EndAfterHelpers(grace));
        // Out of the handler that asked (the menu's Closed event, a button's Click), which stands on what the steps close.
        await Task.Yield();
        var steps = new QuitSteps(Fault.Note);
        steps.Run("the flyouts", () => flyouts?.Stop()); // the panel and the menu close; the icon opens them again only to offer Stop waiting
        // A harness that Ask agent started is ended with its whole tree and its private directory removed: it is nobody's to keep.
        if (window is { } assisting) await steps.RunAsync("Ask agent", assisting.QuitAssistAsync, AssistStep);
        if (helpersStopping is { } stoppingHelpers)
        {
            var bound = (grace ?? HelperSupervisor.GracefulStop) + TimeSpan.FromSeconds(10);
#if TEST_HOOKS
            StopOutcome? outcome = null;
            await steps.RunAsync("the helpers", async () => outcome = await stoppingHelpers, bound);
            if (outcome is { } stopped) RecordQuit(alive, stopped);
#else
            await steps.RunAsync("the helpers", () => stoppingHelpers, bound);
#endif
        }
        steps.Run("the icon", Dispose);
        // Every window the app owns is closed for good, so none is kept alive by a page, a dialog or a flyout that was open.
        steps.Run("the flyout windows", () => flyouts?.CloseWindows());
        steps.Run("the window", () => window?.CloseForQuit());
        QuitSteps.EndsProcess(ExitGrace, EndNow);
        steps.Run("Exit", Exit);
    }

    // The watchdog of the whole quit, off the UI thread (which may be what is stuck): the helpers were asked to stop when the quit began, and are given their own grace before
    // the process ends, so the job that holds them is closed only after that.
    private void EndAfterHelpers(TimeSpan? grace)
    {
        try
        {
            helpersStopping?.Wait((grace ?? HelperSupervisor.GracefulStop) + TimeSpan.FromSeconds(10));
        }
        catch (AggregateException error)
        {
            Fault.Note($"Quit: the helpers did not stop cleanly: {error.GetBaseException()}");
        }
        EndNow();
    }

    // The last resort of a quit. TerminateProcess, not Environment.Exit: Exit runs code that can wait for a thread that is stuck, and the lock must go with the process, not before it.
    private static void EndNow()
    {
        Fault.Note("Quit: the process was still running after the quit; ending it.");
        _ = NativeMethods.TerminateProcess(NativeMethods.GetCurrentProcess(), 0);
    }

    // The helpers' startup: the tray menu's line and Retry, the window's bar, and the tooltip while they are not ready.
    private void OnSupervisorChanged()
    {
        if (disposed || supervisor is not { } helpers || tray is null) return; // a late change must not touch what the quit has closed
        var line = PanelStartup.From(helpers.Startup, helpers.Message, helpers.CanStopWaiting);
        tray.SetStartup(line);
        // The wait is over: a panel or menu opened for Stop waiting has nothing left to offer.
        if (Volatile.Read(ref quitting) == 1 && !line.CanStopWaiting) flyouts?.Stop();
        window?.ShowStartup(line, helpers.RetryAsync, helpers.StopWaitingAsync);
#if TEST_HOOKS
        if (line.CanStopWaiting) OpenPanelDuringTheWait();
#endif
        window?.ShowSetup(helpers.Setup, helpers.CheckAgainAsync, helpers.SuperviseProcessId != 0);
        // A quit brings these changes too (Stop waiting), and starts nothing.
        if ((helpers.Startup is Startup.Ready or Startup.Failed) && Volatile.Read(ref quitting) == 0)
        {
            StartMonitor();
            window?.StartupSettled();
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

    // The tooltip and the mark come from Go's words: the queue's mark, its counts and the scheduler's notes.
    private void OnQueueChanged()
    {
        if (tray is null || monitor is null) return;
        if (supervisor is { Startup: Startup.Starting or Startup.Failed } starting)
            tray.Update(starting.Startup == Startup.Failed ? "attention" : "idle", $"Agent Queue, {starting.Message}");
        else if (monitor.HasOutcome)
        {
            // The Mac's rule and words: what was last read, or that the queue cannot be read, and the scheduler's pressure notes.
            var model = PanelModel.From(monitor.Latest, monitor.Error);
            tray.Update(model.Icon.ToString().ToLowerInvariant(), model.Announcement);
        }
    }
}
