using AgentQueue.Core.Shell;
using AgentQueue.Core.Supervision;
using AgentQueue.Pages;
using AgentQueue.Status;
using Microsoft.UI.Xaml;
using Microsoft.UI.Xaml.Automation;
using Microsoft.UI.Xaml.Controls;

namespace AgentQueue;

/// <summary>The one main window: a NavigationView with the Mac's nine pages in the Mac's order.</summary>
public sealed partial class MainWindow : Window
{
    private readonly QueueMonitor monitor;
    private readonly StartupOptions options;
    private QueuePage? queuePage;
    private SystemPage? systemPage;
    private SchedulingPage? schedulingPage;
    private GeneralPage? generalPage;
    private AgentsPage? agentsPage;
    private PhonePage? phonePage;
    private PermissionsPage? permissionsPage;
    private LearningPage? learningPage;
    private readonly LoginItem login;
    private readonly AssistSession assist;

    internal MainWindow(QueueMonitor monitor, StartupOptions options, LoginItem login)
    {
        this.monitor = monitor;
        this.options = options;
        this.login = login;
        assist = new AssistSession(monitor.Backend.Assist);
        InitializeComponent();
        // The window's own close button is "Close" to a screen reader; the hint's is named for what it dismisses.
        Ui.NameParts(OverflowHint, ("CloseButton", NoticeWords.DismissOverflowHint));
#if TEST_HOOKS
        // The launch check captures the window: it appears without the show animation (the normal build keeps it).
        if (options.SmokeReport is not null)
        {
            var off = 1;
            // A refusal stops the app, so the launch check fails ("the app exited before its report") instead of capturing a fading window.
            System.Runtime.InteropServices.Marshal.ThrowExceptionForHR(
                Tray.NativeMethods.DwmSetWindowAttribute(WinRT.Interop.WindowNative.GetWindowHandle(this), Tray.NativeMethods.DWMWA_TRANSITIONS_FORCEDISABLED, ref off, sizeof(int)));
        }
#endif
        // Windows 11 caption: the title bar is part of the window's content, over the Mica backdrop.
        ExtendsContentIntoTitleBar = true;
        SetTitleBar(AppTitleBar);
        RefreshIcon();
        // The Mac's window size in device pixels at this display's scale, never larger than the work area
        // (a hosted runner's display is small).
        var scale = Math.Max(96, Tray.NativeMethods.GetDpiForWindow(WinRT.Interop.WindowNative.GetWindowHandle(this))) / 96.0;
        var work = Microsoft.UI.Windowing.DisplayArea.GetFromWindowId(AppWindow.Id, Microsoft.UI.Windowing.DisplayAreaFallback.Primary).WorkArea;
        var size = new Windows.Graphics.SizeInt32(Math.Min((int)((options.WindowWidth ?? 1100) * scale), work.Width), Math.Min((int)(760 * scale), work.Height));
        if (!RestorePlacement())
        {
            AppWindow.Resize(size);
            AppWindow.Move(new Windows.Graphics.PointInt32(work.X + ((work.Width - size.Width) / 2), work.Y + ((work.Height - size.Height) / 2)));
        }
        // Section pages, then the Settings header and its pages. The built-in Settings item is hidden (spec section 2).
        foreach (var page in AppDestination.Sections) Navigation.MenuItems.Add(Item(page));
        Navigation.MenuItems.Add(new NavigationViewItemHeader { Content = "Settings" });
        foreach (var page in AppDestination.Settings) Navigation.MenuItems.Add(Item(page));
        monitor.Changed += ShowQueueBadge;
        var initial = options.Page ?? "queue";
        Navigation.SelectedItem = Navigation.MenuItems.OfType<NavigationViewItem>().FirstOrDefault(i => (string)i.Tag == initial)
            ?? throw new InvalidOperationException($"{initial} is not a page.");
        // The sign-in entry may have been changed by another tool while the window was behind others: General reads it again on coming back.
        Activated += (_, args) =>
        {
            focusWish.WindowActive = args.WindowActivationState != WindowActivationState.Deactivated;
            if (focusWish.WindowActive)
            {
                generalPage?.Reactivated();
                TrySetupFocusLater(); // after the framework has put the keyboard where it starts
            }
        };
        // The commands that belong to the window (Refresh belongs to each page's button, Done to the detail), once each from the shared table.
        Commands.Bind(Root, AppCommands.Settings, () => { ShowSettings(); return true; });
        Commands.Bind(Root, AppCommands.Close, () => { HideToTray(); return true; });
        // Closing the window (Ctrl+W, Alt+F4, the caption's X) never stops the queue or the app; Quit in the notification-area menu does.
        AppWindow.Changed += (_, _) => TrackPlacement();
        AppWindow.Closing += (_, closing) =>
        {
            if (quitting) return; // the app's own Quit closes it for good: a window that refuses would keep the process alive
            closing.Cancel = true;
            HideToTray();
        };
    }

    // The taskbar and Alt+Tab icon is the idle mark, drawn from the generated SVG in the taskbar theme's glyph color
    // and drawn again when that theme changes.
    internal void RefreshIcon()
    {
        var hwnd = WinRT.Interop.WindowNative.GetWindowHandle(this);
        foreach (var (kind, size) in new[] { (0u, Tray.MarkIcon.SmallIconSize()), (1u, 32) })
        {
            var icon = Tray.MarkIcon.Create("idle", size, darkGlyph: Tray.MarkIcon.TaskbarIsLight());
            var previous = Tray.NativeMethods.SendMessageW(hwnd, Tray.NativeMethods.WM_SETICON, (UIntPtr)kind, icon);
            if (previous != IntPtr.Zero) _ = Tray.NativeMethods.DestroyIcon(previous);
        }
    }

    private Func<Task>? startupAction;
    private SetupView? setupView;
    private SetupState? lastSetup;
    private readonly SetupPageState setupPage = new();
    private readonly FocusWish focusWish = new();
    private Func<Task>? checkSetupAgain;

    private bool quitting;

    /// <summary>The app is quitting: the window closes for good, whatever page or dialog it shows.</summary>
    internal void CloseForQuit()
    {
        SavePlacement();
        quitting = true;
        Close();
    }

    /// <summary>What the setup page's Quit does: the app's own quit, set by the app.</summary>
    internal Action QuitRequested { get; set; } = () => { };

    /// <summary>
    /// The setup page's state (<see cref="SetupPageState"/> says when it is up). It takes the navigation view's place meanwhile, so nothing behind it can take the
    /// keyboard. canDismiss: the helpers are running, so Done may take a requirement down (it stays down until the answer changes).
    /// </summary>
    internal void ShowSetup(SetupState? state, Func<Task>? checkAgain = null, bool canDismiss = false)
    {
        if (checkAgain is not null) checkSetupAgain = checkAgain;
        if (state is null) return;
        lastSetup = state;
        var arriving = !setupPage.Visible;
        if (!setupPage.Update(state))
        {
            HideSetup();
            return;
        }
        if (setupView is null)
        {
            setupView = new SetupView(monitor.Backend.Desktop, () => checkSetupAgain?.Invoke() ?? Task.CompletedTask, () =>
            {
                setupPage.Dismiss(lastSetup);
                HideSetup();
            }, () => QuitRequested(), setupPage.Press);
            Grid.SetRow(setupView, 3);
            Root.Children.Add(setupView);
            setupView.Loaded += (_, _) => TrySetupFocusLater();
            Root.GotFocus += (_, _) => { if (focusWish.Pending) TrySetupFocusLater(); };
        }
        Navigation.Visibility = Visibility.Collapsed;
        StartupBar.Visibility = Visibility.Collapsed;
        OverflowHint.Visibility = Visibility.Collapsed;
        setupView.Visibility = Visibility.Visible;
        setupView.Show(state, canDismiss);
        // The keyboard goes to Check again, or Done, once the page is laid out and the window is active: asked once at arrival it can lose to either, so the wish is held and
        // tried at every event that can change that (see FocusWish).
        if (arriving)
        {
            focusWish.Wish();
            TrySetupFocus();
            TrySetupFocusLater();
        }
    }

    private void TrySetupFocusLater() => _ = DispatcherQueue.TryEnqueue(Microsoft.UI.Dispatching.DispatcherQueuePriority.Low, TrySetupFocus);

    private void TrySetupFocus()
    {
        if (setupView is not { } page || !setupPage.Visible) return;
        focusWish.PageReady = page.IsLoaded && page.XamlRoot is not null;
        focusWish.Try(KeyboardHolder(page), page.FocusPrimary);
    }

    // The keyboard is where it starts (nothing, the title bar, or an element in a part that is no longer shown), on the page, or somewhere a person put it.
    private FocusHolder KeyboardHolder(SetupView page)
    {
        if (page.XamlRoot is null) return FocusHolder.Default;
        var focused = Microsoft.UI.Xaml.Input.FocusManager.GetFocusedElement(page.XamlRoot) as DependencyObject;
        bool inPage = false, inTitleBar = false, hidden = false;
        for (var at = focused; at is not null; at = Microsoft.UI.Xaml.Media.VisualTreeHelper.GetParent(at))
        {
            inPage |= ReferenceEquals(at, page);
            inTitleBar |= ReferenceEquals(at, AppTitleBar);
            hidden |= at is UIElement { Visibility: Visibility.Collapsed } && !ReferenceEquals(at, page);
        }
        return FocusWish.Classify(focused is not null, inPage, inTitleBar, hidden);
    }

    /// <summary>Whether the page is up and has not had the keyboard it wished for yet: a report waits for this to settle, and says why when it does not.</summary>
    internal bool SetupFocusPending => setupPage.Visible && focusWish.Pending;

    /// <summary>Whether the setup page has been up at any time in this run: a start with a sound install never shows it.</summary>
    internal bool SetupEverShown => setupPage.EverShown;

    private void HideSetup()
    {
        if (setupView is null || setupView.Visibility == Visibility.Collapsed) return;
        setupView.Visibility = Visibility.Collapsed;
        Navigation.Visibility = Visibility.Visible;
        OverflowHint.Visibility = Visibility.Visible;
        StartupBar.Visibility = StartupBar.IsOpen ? Visibility.Visible : Visibility.Collapsed;
        LookForCrash();
    }

    /// <summary>
    /// Asks for the setup page (<c>--setup</c>, a second launch's too). It shows the question first, never the last answer: that answer was true when it was given, and
    /// the check that follows is the one that says now. The window comes to the front.
    /// </summary>
    internal void RequestSetup()
    {
        setupPage.Request();
        ShowSetup(SetupState.Checking);
        Reveal();
    }

    /// <summary>
    /// The helpers' startup, as <c>supervise</c> reports it: "Starting…" while they come up, and a failure with its reason
    /// and Retry (the Mac shows the same in its status item menu). Nothing shows once they are ready.
    /// </summary>
    internal void ShowStartup(PanelStartup line, Func<Task> retry, Func<Task> stopWaiting)
    {
        startupAction = line.CanStopWaiting ? stopWaiting : retry;
        StartupBar.IsOpen = line.Line.Length > 0;
        StartupBar.Severity = line.CanRetry ? InfoBarSeverity.Error : InfoBarSeverity.Informational;
        StartupBar.Message = line.Line;
        StartupRetry.Content = line.Action ?? PanelStartup.Retry;
        StartupRetry.Visibility = line.Action is null ? Visibility.Collapsed : Visibility.Visible;
        StartupBar.Visibility = StartupBar.IsOpen && !setupPage.Visible ? Visibility.Visible : Visibility.Collapsed;
    }

    internal string StartupText => StartupBar.IsOpen ? StartupBar.Message : "";

    internal Button StartupButton => StartupRetry;

    /// <summary>The startup line's button, for the launch check; empty when there is none.</summary>
    internal string StartupAction => StartupBar.IsOpen && StartupRetry.Visibility == Visibility.Visible ? (string)StartupRetry.Content : "";

    private void OnStartupRetry(object sender, RoutedEventArgs args)
    {
        if (startupAction is { } act) Fault.Run(act);
    }

    /// <summary>Opens a page by its id, as the notification-area menu's Settings does.</summary>
    internal void ShowPage(string id)
    {
        Navigation.SelectedItem = Navigation.MenuItems.OfType<NavigationViewItem>().First(i => (string)i.Tag == id);
        Reveal();
    }

    /// <summary>
    /// Settings…: the Settings page the window is on, else General (the Mac's <c>show(.settings)</c>). The notification-area menu's Settings and
    /// Ctrl+, are the same request.
    /// </summary>
    internal void ShowSettings()
    {
        var current = (Navigation.SelectedItem as NavigationViewItem)?.Tag as string;
        ShowPage(AppDestination.All.Any(d => d.Id == current && d.InSettings) ? current! : "general");
        Commands.Record(AppCommands.Settings); // after the page is up, so whoever waits on the record sees its effect
    }

    // Running plus waiting jobs on Queue, as the Mac's sidebar has; the item's name says both counts, since the badge itself is not read.
    private void ShowQueueBadge()
    {
        var item = Navigation.MenuItems.OfType<NavigationViewItem>().First(i => (string)i.Tag == "queue");
        var count = QueueBadge.Count(monitor.Latest);
        if (count == 0) item.InfoBadge = null;
        else if (item.InfoBadge is { } badge) badge.Value = count;
        else item.InfoBadge = new InfoBadge { Value = count };
        AutomationProperties.SetName(item, QueueBadge.Name(AppDestination.All[0].Title, monitor.Latest));
    }

    private Button ReportButton()
    {
        var report = Ui.Named(new Button { Content = ProblemReport.MenuTitle }, ProblemReport.MenuTitle);
        report.Click += (_, _) => ReportProblem();
#if TEST_HOOKS
        if (options.PressReportProblem) report.Loaded += (_, _) => new Microsoft.UI.Xaml.Automation.Peers.ButtonAutomationPeer(report).Invoke();
#endif
        return report;
    }

    private static NavigationViewItem Item(AppDestination page)
    {
        var item = new NavigationViewItem { Content = page.Title, Tag = page.Id, Icon = new FontIcon { Glyph = page.Glyph } };
        AutomationProperties.SetName(item, page.Title);
        return item;
    }

    // What closing the window does, and what the launch check's hidden-timer proof does too.
    internal void HideToTray()
    {
        SavePlacement();
        AppWindow.Hide();
        monitor.WindowVisible = false;
        Commands.Record(AppCommands.Close);
    }

    /// <summary>
    /// Shows the window and brings it forward, as a second launch and the icon's Open do: from the notification area, from behind other windows
    /// and from the taskbar (a minimized window is restored). A second launch has granted this process the foreground; where Windows still
    /// refuses it, the taskbar button flashes, which is Windows' own answer to a window that may not take it.
    /// </summary>
    internal void Reveal()
    {
        monitor.WindowVisible = true;
        if (AppWindow.Presenter is Microsoft.UI.Windowing.OverlappedPresenter { State: Microsoft.UI.Windowing.OverlappedPresenterState.Minimized } minimized) minimized.Restore();
        AppWindow.Show();
        PlacementShown();
        Activate();
        _ = Tray.NativeMethods.SetForegroundWindow(WinRT.Interop.WindowNative.GetWindowHandle(this));
        LookForCrash();
        // A sign-in start shows the window later than the page arrived, when its first try at the keyboard had nothing to land on: try again, if it is not on the page already.
        TrySetupFocusLater();
    }

    /// <summary>Shows the first-run hint about the overflow area, once per user.</summary>
    internal void ShowOverflowHintOnce()
    {
        if (UiState.Has("overflow-hint")) return;
        UiState.Set("overflow-hint");
        OverflowHint.IsOpen = true;
    }

    internal int NavigationItemCount() => Navigation.MenuItems.OfType<NavigationViewItem>().Count();

    internal int RenderedJobRows() => queuePage?.RenderedRows ?? 0;

    internal int TrimmedRowTexts() => queuePage?.TrimmedRowTexts ?? 0;

    internal bool DetailReady => queuePage?.DetailReady ?? true;

    internal bool ErrorBarOpen() => queuePage?.ShowsError ?? false;

    internal int QueueLoads => queuePage?.Loads ?? 0;

    internal bool QueueListening => queuePage?.IsListening ?? false;

    /// <summary>Whether the window is on screen; a sign-in launch has none until something asks for one.</summary>
    internal bool IsShown => AppWindow.IsVisible;

    internal bool SystemListening => systemPage?.IsListening ?? false;

    /// <summary>Ends a running Ask agent harness and removes its private directory; the app calls it first when it quits.</summary>
    internal Task QuitAssistAsync() => assist.QuitAsync();

    /// <summary>Whether the Ask agent dialog the launch asked for is open and has what it shows (the report, or the answer when the launch sends).</summary>
    internal bool AssistReady => !options.AssistOpen || (systemPage?.Assistance is { Settled: true } dialog && (!options.AssistSend || dialog.Answered));

    internal bool SchedulingListening => schedulingPage?.IsListening ?? false;

    /// <summary>Whether the Learning page, if it is the open one, has an outcome for its first read and for the group the launch asked for; whether it is listening.</summary>
    internal bool LearningRead => (learningPage?.HasRead ?? options.DebugPlaceholder) && (learningPage?.GroupReady ?? true);

    internal bool LearningListening => learningPage?.IsListening ?? false;

    /// <summary>What the Phone access page does once Go has recorded a change: tells the helper supervisor to start or stop the service. The app sets it; a recorded run sets nothing.</summary>
    internal Func<bool, Task> HelpersPhoneAccess { get; set; } = _ => Task.CompletedTask;

    /// <summary>Whether the Phone access page, if it is the open one, has an outcome for its first read; likewise the Permissions page.</summary>
    internal bool PhoneRead => phonePage?.HasRead ?? options.DebugPlaceholder;

    internal bool PermissionsRead => permissionsPage?.HasRead ?? options.DebugPlaceholder;

    /// <summary>Whether the Phone access page is polling the status, which it does while it and the window are on screen.</summary>
    internal bool PhoneListening => phonePage?.IsListening ?? false;

    /// <summary>Whether the Agents page, if it is the open one, has an outcome for its first read.</summary>
    internal bool AgentsRead => agentsPage?.HasRead ?? options.DebugPlaceholder;

#if TEST_HOOKS
    /// <summary>Points a recorded run's check at another recorded answer; the page's proof swaps between the two Go wrote.</summary>
    internal Action<string>? SwapRecordedSetup { get; set; }

    internal Task<PageProof>? ProveSetupAsync() => setupView is { } view && SwapRecordedSetup is { } swap
        ? view.ProveAsync(options.SetupFixture!, swap, () => setupPage.Visible, () => { setupPage.Request(); ShowSetup(lastSetup); }, () => focusWish.Settled, ProveArrivalFromNavigationAsync)
        : null;

    // The page arrives while a person is in another page, the keyboard in the navigation view (a page that arrives by itself, a requirement found while the queue is
    // open): the navigation view is hidden as the page arrives, and the keyboard must still go to the page.
    private async Task<(bool Ok, string Seen)> ProveArrivalFromNavigationAsync()
    {
        var state = lastSetup!;
        setupPage.Dismiss(state);
        HideSetup();
        // The navigation view is shown again and has to be laid out before it can take the keyboard: a dispatcher round trip, then the keyboard is put in it.
        Root.UpdateLayout();
        var laidOut = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        _ = DispatcherQueue.TryEnqueue(Microsoft.UI.Dispatching.DispatcherQueuePriority.Low, () => laidOut.SetResult());
        await ProofKitWait(laidOut.Task);
        var item = Navigation.MenuItems.OfType<NavigationViewItem>().First();
        var placed = item.Focus(FocusState.Keyboard) && ReferenceEquals(Microsoft.UI.Xaml.Input.FocusManager.GetFocusedElement(Content.XamlRoot), item);
        setupPage.Request();
        ShowSetup(state);
        await ProofKitWait(focusWish.Settled);
        var on = Microsoft.UI.Xaml.Input.FocusManager.GetFocusedElement(Content.XamlRoot);
        var expected = state.Kind == SetupKind.Ready ? "Done" : "Check again";
        var seenOn = on is Microsoft.UI.Xaml.Controls.Button button ? Microsoft.UI.Xaml.Automation.AutomationProperties.GetName(button) : on?.GetType().Name ?? "nothing";
        return (placed && seenOn == expected, $"keyboard placed in the navigation view: {placed}; after the page arrived it is on '{seenOn}', expected '{expected}' ({focusWish.State})");
    }

    private static Task ProofKitWait(Task task) => task.WaitAsync(TimeSpan.FromSeconds(10));

    /// <summary>The setup page and the check behind it, for the report: whether it was ever up, what it says, and what the supervisor's question cost.</summary>
    internal Dictionary<string, object?> SetupShown(HelperSupervisor? supervisor)
    {
        var shown = setupView?.Shown() ?? [];
        shown["kind"] = lastSetup?.Kind.ToString();
        shown["pageShown"] = setupPage.Visible;
        shown["focusWish"] = focusWish.State;
        shown["everShown"] = SetupEverShown;
        shown["navigationShown"] = Navigation.Visibility == Visibility.Visible;
        shown["asked"] = supervisor?.Setup?.Kind.ToString();
        shown["askedMilliseconds"] = supervisor is null ? null : (long)supervisor.SetupTook.TotalMilliseconds;
        return shown;
    }

    internal Task<SystemPage.SystemProof>? ProveSystemAsync() => systemPage?.ProveAsync();

    internal Dictionary<string, string>? SystemShown() => systemPage?.Shown();

    internal Task<PageProof>? ProveSchedulingAsync() => schedulingPage?.ProveAsync();

    internal Dictionary<string, string>? SchedulingShown() => schedulingPage?.Shown();

    internal Task<PageProof>? ProveAgentsAsync() => agentsPage?.ProveAsync();

    internal Dictionary<string, string>? AgentsShown() => agentsPage?.Shown();

    internal Task<PageProof>? ProveAssistAsync() => systemPage?.ProveAssistAsync();

    internal Dictionary<string, string>? AssistShown() => systemPage?.Assistance?.Shown();

    internal Task<PageProof>? ProveLearningAsync() => learningPage?.ProveAsync();

    internal Dictionary<string, string>? LearningShown() => learningPage?.Shown();

    internal Task<PageProof>? ProvePhoneAsync() => phonePage?.ProveAsync();

    internal Dictionary<string, string>? PhoneShown() => phonePage?.Shown();

    internal Task<PageProof>? ProvePermissionsAsync() => permissionsPage?.ProveAsync();

    internal Dictionary<string, string>? PermissionsShown() => permissionsPage?.Shown();

    internal Task<PageProof>? ProveGeneralAsync() => generalPage?.ProveAsync();

    internal Dictionary<string, string>? GeneralShown() => generalPage?.Shown();

    // Anonymous objects, not tuples: the report serializes members by name, and a tuple's names exist only at compile time (it would be written as {}).
    internal object? QueueNotes() => queuePage?.NotesButton is { } notes ? new { notes.Shown, notes.Text, notes.Name } : null;

    internal object? QueueHint() => queuePage?.AdviceHintShown is { } hint ? new { hint.Shown, hint.Text, hint.Name, hint.Help, hint.Tip } : null;

    internal object? QueueMeters() => queuePage?.HostMeters is { Visibility: Visibility.Visible } meters ? new { meters.Shown.Memory, meters.Shown.Pressure, meters.Shown.Cpu, meters.Shown.TopApp, meters.Shown.Name } : null;

    internal (bool Acquired, bool SameRows, bool FocusKept, bool Updated)? ProveInPlaceUpdate() => queuePage?.ProveInPlaceUpdate();

    internal (bool Swapped, bool Promoted, bool Removed, bool Restored, string RowNames, bool FocusKeptOnSwap, bool FocusKeptOnPromote)? ProveReorder() => queuePage?.ProveReorder();

    internal Task<(bool Acquired, bool NoticeShown, bool FocusKept, bool CloseNamed, bool NoticeExpires, bool ErrorAnnounced, bool LayoutStable)>? ProveChangeAsync() => queuePage?.ProveChangeAsync();

    internal Task<string[]>? ProveBulkMoveAsync() => queuePage?.ProveBulkMoveAsync();

    internal string SelectionText => queuePage?.SelectionText ?? "";

    // The same two steps closing the window and the tray's Open take.
    internal (bool StoppedWhenHidden, bool RunningWhenShown)? ProveHiddenTimer() => queuePage?.ProveHiddenTimer(
        HideToTray,
        Reveal);

    internal Task<QueuePage.DetailProof>? ProveDetailAsync() => queuePage?.ProveDetailAsync();

    internal bool StartElapsedProof() => queuePage?.StartElapsedProof() ?? false;

    internal (bool Ticked, bool Restored, int Timer)? ElapsedProofResult() => queuePage?.ElapsedProofResult();
#endif

    /// <summary>Leaves the Queue page and comes back, which the launch check uses to prove a cached page keeps updating.</summary>
    internal void Revisit()
    {
        ShowPage("learning");
        _ = DispatcherQueue.TryEnqueue(Microsoft.UI.Dispatching.DispatcherQueuePriority.Low, () => ShowPage("queue"));
    }

    internal bool OverflowHintVisible => OverflowHint.IsOpen;

    internal string? OverflowHintCloseName => Ui.PartName(OverflowHint, "CloseButton");

    /// <summary>Open popups, which include an open <see cref="ContentDialog"/>; the launch check uses it to see the confirmation.</summary>
    internal int OpenPopups() => Microsoft.UI.Xaml.Media.VisualTreeHelper.GetOpenPopupsForXamlRoot(Content.XamlRoot).Count;

    // The page's detail takes the Mac's column beside it; the pane shrinks to its icons meanwhile, so the rows keep the room the
    // Mac's keep (the window is narrower than the Mac's minimum plus a 260 px pane).
    private QueuePage NewQueuePage()
    {
        var page = new QueuePage(monitor, options.Confirm, options.OpenJob, ShowLearning, () => ShowPage("system"), options.PickWaiting);
        page.InspectorChanged += SetPaneForInspector;
        return page;
    }

    // A job's Learning link and "Open learned workload": the Learning page, with that group open beside the list.
    private void ShowLearning(string id)
    {
        ShowPage("learning");
        learningPage?.OpenGroup(id);
    }

    // Learning's group is in the same column beside the list, so the pane is icons only while one is open, as it is for a job's detail.
    private LearningPage NewLearningPage()
    {
        var page = new LearningPage(monitor);
        page.InspectorChanged += SetPaneForInspector;
        if (options.SelectGroup is { } group) page.OpenGroup(group);
        return page;
    }

    private (NavigationViewPaneDisplayMode Mode, bool Open)? savedPane;

#if TEST_HOOKS
    /// <summary>
    /// The launch check's proof of the pane: it is saved and put back as it was around the detail, including when the window is narrowed while
    /// the detail is open, where an open Auto pane would float over the page.
    /// </summary>
    internal async Task<(bool Started, bool Restored, bool NotOverTheContent, bool RestoredAfterTheWidthWasBack, string Seen)> ProvePaneAsync()
    {
        var original = AppWindow.Size;
        // A known wide start: the window is as wide as the screen allows, then the state the proof begins from is read and reported.
        var wide = new Windows.Graphics.SizeInt32(Math.Max(original.Width, 1400), original.Height);
        AppWindow.Resize(wide);
        await WidthAsync(() => Navigation.ActualWidth >= Navigation.ExpandedModeThresholdWidth, "the window to be wide enough for an expanded pane");
        var (mode, open) = (Navigation.PaneDisplayMode, Navigation.IsPaneOpen);
        var started = mode == NavigationViewPaneDisplayMode.Auto && open && Navigation.DisplayMode == NavigationViewDisplayMode.Expanded;
        var startedSeen = $"start: display {Navigation.DisplayMode}, mode {mode}, open {open}";
        var wideWidth = Navigation.ActualWidth;
        SetPaneForInspector(true);
        AppWindow.Resize(new Windows.Graphics.SizeInt32(Math.Min(wide.Width, 800), wide.Height));
        await WidthAsync(() => Navigation.ActualWidth < Navigation.ExpandedModeThresholdWidth, "the window to be narrower than an expanded pane needs");
        SetPaneForInspector(false);
        var over = Navigation.DisplayMode != NavigationViewDisplayMode.Expanded && Navigation.IsPaneOpen;
        var restored = Navigation.PaneDisplayMode == mode;
        var seen = $"{startedSeen}; narrow: display {Navigation.DisplayMode}, mode {Navigation.PaneDisplayMode}, open {Navigation.IsPaneOpen}";
        AppWindow.Resize(wide);
        await WidthAsync(() => Navigation.ActualWidth >= wideWidth, "the width to come back");
        seen += $"; back: display {Navigation.DisplayMode}, mode {Navigation.PaneDisplayMode}, open {Navigation.IsPaneOpen}";
        var backAsItWas = Navigation.PaneDisplayMode == mode && Navigation.IsPaneOpen == open;
        AppWindow.Resize(original);
        return (started, restored, !over, backAsItWas, seen);
    }

    // Waits for the navigation view's width to satisfy a condition, on its size changes, and names the step when it never does.
    private async Task WidthAsync(Func<bool> reached, string step)
    {
        var changed = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        void OnSize(object sender, SizeChangedEventArgs args) { if (reached()) changed.TrySetResult(); }
        Navigation.SizeChanged += OnSize;
        try
        {
            if (reached()) return;
            try { await changed.Task.WaitAsync(TimeSpan.FromSeconds(10)); }
            catch (TimeoutException) { throw new InvalidOperationException("Timed out waiting for " + step + $" (width {Navigation.ActualWidth})."); }
        }
        finally { Navigation.SizeChanged -= OnSize; }
    }
#endif

    // While a job's detail is open the pane is icons only and closed (an open compact pane would float over the page); what it was is
    // saved and put back as it was, on closing the detail and on leaving the Queue page.
    private void SetPaneForInspector(bool compact)
    {
        if (compact && savedPane is null)
        {
            savedPane = (Navigation.PaneDisplayMode, Navigation.IsPaneOpen);
            Navigation.PaneDisplayMode = NavigationViewPaneDisplayMode.LeftCompact;
            Navigation.IsPaneOpen = false;
        }
        else if (!compact && savedPane is { } saved)
        {
            Navigation.PaneDisplayMode = saved.Mode;
            // Auto decides by the width the window has now, which may have changed while the detail was open: an open pane is put
            // back only where the pane is expanded; open in a narrower window it would float over the page.
            Navigation.IsPaneOpen = saved.Open && (saved.Mode != NavigationViewPaneDisplayMode.Auto || Navigation.DisplayMode == NavigationViewDisplayMode.Expanded);
            savedPane = null;
        }
    }

    private void OnSelectionChanged(NavigationView sender, NavigationViewSelectionChangedEventArgs args)
    {
        if (args.SelectedItemContainer?.Tag is not string id) return;
        var page = AppDestination.All.First(d => d.Id == id);
        // The taskbar and Alt+Tab name the page (the Mac names its window after it).
        Title = $"{page.Title} - Agent Queue";
        SetPaneForInspector((id == "queue" && queuePage?.InspectorIsOpen == true) || (id == "learning" && learningPage?.InspectorIsOpen == true));
        UIElement view = id switch
        {
            // The placeholder a page replaced, for a capture of the page as it was (the launch check's "before").
            _ when options.DebugPlaceholder && id == options.Page => PageScaffold.Placeholder(page),
            "queue" => queuePage ??= NewQueuePage(),
            "system" => systemPage ??= new SystemPage(monitor, () => ShowPage("scheduling"), assist, options.AssistOpen, options.AssistSend),
            "learning" => learningPage ??= NewLearningPage(),
            "scheduling" => schedulingPage ??= new SchedulingPage(monitor),
            "general" => generalPage ??= new GeneralPage(login, monitor.Backend.Desktop),
            "agents" => agentsPage ??= new AgentsPage(monitor.Backend),
            "phoneAccess" => phonePage ??= new PhonePage(monitor, on => HelpersPhoneAccess(on)),
            "permissions" => permissionsPage ??= new PermissionsPage(monitor.Backend),
            "updates" => PageScaffold.Placeholder(page, ReportButton()),
            _ => PageScaffold.Placeholder(page),
        };
        sender.Content = view;
    }
}
