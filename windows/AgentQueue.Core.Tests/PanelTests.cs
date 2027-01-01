using System.Text.Json.Nodes;
using AgentQueue.Core.Contract;
using AgentQueue.Core.Shell;

namespace AgentQueue.Core.Tests;

/// <summary>The quick panel's placement, its open and close rules, what it says and that it says what the Mac's panel does.</summary>
public class PanelTests
{
    private static ScreenRect Rect(int left, int top, int width, int height) => new(left, top, left + width, top + height);

    // A 1920x1080 monitor at the origin with a 48-pixel taskbar on each edge in turn.
    private static readonly ScreenRect Monitor = Rect(0, 0, 1920, 1080);
    private static readonly ScreenRect WorkBottom = Rect(0, 0, 1920, 1032), WorkTop = Rect(0, 48, 1920, 1032), WorkLeft = Rect(48, 0, 1872, 1080), WorkRight = Rect(0, 0, 1872, 1080);

    public static IEnumerable<object[]> Placements => Cases.Select(c => new object[] { c.Name, c.Monitor, c.Work, c.Icon, c.Scale, c.Content, c.Expected });

    private static readonly (string Name, ScreenRect Monitor, ScreenRect Work, ScreenRect Icon, double Scale, int Content, PanelFrame Expected)[] Cases =
    [
        // A bottom taskbar: the panel stands above the icon, centered on it, with the 4-pixel gap.
        ("bottom edge", Monitor, WorkBottom, Rect(1800, 1000, 24, 32), 1.0, 400, new PanelFrame(1552, 596, 360, 400, PanelEdge.Bottom, false)),
        // Centered on an icon away from the corner, and (above) kept 8 pixels inside the work area for an icon in the corner.
        ("bottom edge, icon mid-taskbar", Monitor, WorkBottom, Rect(900, 1000, 24, 32), 1.0, 400, new PanelFrame(732, 596, 360, 400, PanelEdge.Bottom, false)),
        ("top edge", Monitor, WorkTop, Rect(1800, 8, 24, 32), 1.0, 400, new PanelFrame(1552, 56, 360, 400, PanelEdge.Top, false)),
        ("left edge", Monitor, WorkLeft, Rect(8, 1000, 32, 24), 1.0, 400, new PanelFrame(56, 672, 360, 400, PanelEdge.Left, false)),
        ("right edge", Monitor, WorkRight, Rect(1880, 500, 32, 24), 1.0, 400, new PanelFrame(1504, 312, 360, 400, PanelEdge.Right, false)),
        // A second monitor to the left of the primary one has negative coordinates, and the panel stays on it.
        ("left monitor", Rect(-1920, 0, 1920, 1080), Rect(-1920, 0, 1920, 1032), Rect(-100, 1000, 24, 32), 1.0, 300, new PanelFrame(-368, 696, 360, 300, PanelEdge.Bottom, false)),
        // A monitor above the primary one, with the taskbar at its bottom.
        ("monitor above", Rect(0, -1080, 1920, 1080), Rect(0, -1080, 1920, 1032), Rect(1800, -40, 24, 32), 1.0, 300, new PanelFrame(1552, -356, 360, 300, PanelEdge.Bottom, false)),
        // The scale multiplies the panel's width, its height, the gap and the margin: 150 % and 200 %.
        ("150 percent", Monitor, WorkBottom, Rect(1800, 990, 36, 42), 1.5, 400, new PanelFrame(1368, 384, 540, 600, PanelEdge.Bottom, false)),
        ("200 percent", Rect(0, 0, 3840, 2160), Rect(0, 0, 3840, 2064), Rect(3700, 2010, 48, 54), 2.0, 400, new PanelFrame(3104, 1202, 720, 800, PanelEdge.Bottom, false)),
        // At 125 % the pixel sizes are rounded, never fractional.
        ("125 percent", Monitor, WorkBottom, Rect(1800, 1000, 30, 32), 1.25, 333, new PanelFrame(1460, 579, 450, 416, PanelEdge.Bottom, false)),
        // An icon in the overflow flyout stands inside the work area above the taskbar: the docked edge still decides, and the panel stays inside the work area.
        ("overflow flyout", Monitor, WorkBottom, Rect(1700, 880, 24, 24), 1.0, 400, new PanelFrame(1532, 476, 360, 400, PanelEdge.Bottom, false)),
        // A taller content than the work area allows gets the whole work area less the margins, and scrolls.
        ("taller than the screen", Monitor, WorkBottom, Rect(1800, 1000, 24, 32), 1.0, 2000, new PanelFrame(1552, 8, 360, 1016, PanelEdge.Bottom, true)),
        // A taskbar that hides leaves the whole monitor as the work area: the nearest screen edge to the icon decides.
        ("auto-hidden taskbar at the bottom", Monitor, Monitor, Rect(1800, 1040, 24, 32), 1.0, 400, new PanelFrame(1552, 636, 360, 400, PanelEdge.Bottom, false)),
        ("auto-hidden taskbar at the top", Monitor, Monitor, Rect(1800, 4, 24, 32), 1.0, 400, new PanelFrame(1552, 40, 360, 400, PanelEdge.Top, false)),
    ];

    [Theory]
    [MemberData(nameof(Placements))]
    public void ThePanelStandsAtTheIconsCornerInsideTheWorkArea(string name, ScreenRect monitor, ScreenRect work, ScreenRect icon, double scale, int contentDip, PanelFrame expected)
    {
        var frame = PanelPlacement.Place(icon, monitor, work, scale, contentDip);
        Assert.True(expected == frame, $"{name}: expected {expected}, got {frame}");
        // Whatever the case, the panel is inside the work area and (unless the screen cannot hold it) clear of the icon's edge.
        Assert.InRange(frame.X, work.Left, work.Right - frame.Width);
        Assert.InRange(frame.Y, work.Top, work.Bottom - frame.Height);
    }

    [Fact]
    public void AMixedDpiPairKeepsEachMonitorsOwnScale()
    {
        // The same icon on a 100 % and on a 200 % monitor: the pixel frame is twice the size, and both are the same size in device-independent pixels.
        var one = PanelPlacement.Place(Rect(1800, 1000, 24, 32), Monitor, WorkBottom, 1.0, 400);
        var two = PanelPlacement.Place(Rect(3600, 2000, 48, 64), Rect(0, 0, 3840, 2160), Rect(0, 0, 3840, 2064), 2.0, 400);
        Assert.Equal((one.Width * 2, one.Height * 2), (two.Width, two.Height));
    }

    [Fact]
    public void ThePanelNeverLeavesAScreenTooSmallForIt()
    {
        var work = Rect(0, 0, 300, 200);
        var frame = PanelPlacement.Place(Rect(280, 180, 20, 20), Rect(0, 0, 300, 220), work, 1.0, 400);
        Assert.Equal(284, frame.Width);
        Assert.Equal(184, frame.Height);
        Assert.True(frame.Scrolls);
        Assert.InRange(frame.X, 0, 300);
    }

    [Fact]
    public void ARefusedScaleIsAnError() => Assert.Throws<ArgumentOutOfRangeException>(() => PanelPlacement.Place(Rect(0, 0, 1, 1), Monitor, WorkBottom, 0, 100));

    [Theory]
    [InlineData("bottom")]
    [InlineData("top")]
    [InlineData("left")]
    [InlineData("right")]
    public void AnIconTheShellHasNotPlacedStandsAtTheTaskbarsEnd(string edge)
    {
        var work = edge switch { "bottom" => WorkBottom, "top" => WorkTop, "left" => WorkLeft, _ => WorkRight };
        var icon = PanelPlacement.IconWhenUnknown(Monitor, work);
        Assert.Equal(edge, PanelPlacement.EdgeOf(Monitor, work, icon).ToString().ToLowerInvariant());
        var frame = PanelPlacement.Place(icon, Monitor, work, 1.0, 400);
        Assert.InRange(frame.X, work.Left, work.Right - frame.Width);
        Assert.InRange(frame.Y, work.Top, work.Bottom - frame.Height);
    }

    [Fact]
    public void TheEdgeIsTheOneNearestTheIconWhenTwoAreDocked()
    {
        // Taskbars on the bottom and on the right (a vertical one beside a horizontal one): the icon's own side decides.
        var work = Rect(0, 0, 1872, 1032);
        Assert.Equal(PanelEdge.Bottom, PanelPlacement.EdgeOf(Monitor, work, Rect(900, 1030, 24, 32)));
        Assert.Equal(PanelEdge.Right, PanelPlacement.EdgeOf(Monitor, work, Rect(1890, 500, 24, 32)));
    }

    // ---- the panel's open and close rules

    [Fact]
    public void AClickOpensAClosedPanelAndClosesAnOpenOne()
    {
        var state = new PanelState();
        Assert.Equal(PanelStep.Open, state.Select(PanelInput.Mouse));
        Assert.True(state.IsOpen);
        Assert.Equal(PanelStep.Close, state.Select(PanelInput.Mouse));
        Assert.False(state.IsOpen);
    }

    [Fact]
    public void TheKeyboardOpensItAndAKeySelectionThatFindsItOpenIsTheRepeatOfTheSamePress()
    {
        var state = new PanelState();
        Assert.Equal(PanelStep.Open, state.Select(PanelInput.Keyboard));
        // Enter may be reported twice for one press: the second finds the panel open, and it stays open. Escape closes it.
        Assert.Equal(PanelStep.Ignore, state.Select(PanelInput.Keyboard));
        Assert.True(state.IsOpen);
        Assert.True(state.Close());
        Assert.Equal(PanelStep.Open, state.Select(PanelInput.Keyboard));
    }

    [Fact]
    public void AClickOnTheIconThatTookTheActivationFirstClosesItAndDoesNotOpenItAgain()
    {
        var state = new PanelState();
        _ = state.Select(PanelInput.Mouse);
        // Windows activates the taskbar as the press begins (the panel closes), then reports the press, then the selection.
        Assert.True(state.LostActivation(toTheIcon: true));
        state.ButtonDown();
        Assert.Equal(PanelStep.Ignore, state.Select(PanelInput.Mouse));
        Assert.False(state.IsOpen);
        // The press is spent: the next click opens it.
        state.ButtonDown();
        Assert.Equal(PanelStep.Open, state.Select(PanelInput.Mouse));
    }

    [Fact]
    public void APressReportedBeforeTheActivationMovesIsTheSameClick()
    {
        var state = new PanelState();
        _ = state.Select(PanelInput.Mouse);
        state.ButtonDown();
        Assert.True(state.LostActivation(toTheIcon: true));
        Assert.Equal(PanelStep.Ignore, state.Select(PanelInput.Mouse));
        state.ButtonDown();
        Assert.Equal(PanelStep.Open, state.Select(PanelInput.Mouse));
    }

    [Fact]
    public void AReportedPressOnAnOpenPanelThatKeepsTheActivationClosesIt()
    {
        var state = new PanelState();
        _ = state.Select(PanelInput.Mouse);
        state.ButtonDown();
        Assert.Equal(PanelStep.Close, state.Select(PanelInput.Mouse));
    }

    [Fact]
    public void AClickIsNotEatenWhenThePanelWentForAnotherReason()
    {
        var state = new PanelState();
        _ = state.Select(PanelInput.Mouse);
        // The activation went to another window (Alt+Tab, a click elsewhere): no press on the icon is owed an answer.
        Assert.True(state.LostActivation(toTheIcon: false));
        state.ButtonDown();
        Assert.Equal(PanelStep.Open, state.Select(PanelInput.Mouse));
    }

    [Fact]
    public void ALossThatNoPressFollowsIsForgottenByTheNextIconEvent()
    {
        var state = new PanelState();
        _ = state.Select(PanelInput.Mouse);
        _ = state.LostActivation(toTheIcon: true);
        // The pointer moved on the icon, or a tip came: what closed the panel was not a press that is still to arrive.
        state.Other();
        state.ButtonDown();
        Assert.Equal(PanelStep.Open, state.Select(PanelInput.Mouse));
    }

    [Fact]
    public void ASelectionWithNoReportedPressStillKnowsTheLossBeforeIt()
    {
        var state = new PanelState();
        _ = state.Select(PanelInput.Mouse);
        _ = state.LostActivation(toTheIcon: true);
        Assert.Equal(PanelStep.Ignore, state.Select(PanelInput.Mouse));
        Assert.Equal(PanelStep.Open, state.Select(PanelInput.Mouse));
    }

    [Fact]
    public void AKeySelectionNeverReadsAPressAndSpendsTheLossNote()
    {
        var state = new PanelState();
        _ = state.Select(PanelInput.Mouse);
        _ = state.LostActivation(toTheIcon: true);
        Assert.Equal(PanelStep.Open, state.Select(PanelInput.Keyboard));
        Assert.True(state.Close());
        Assert.Equal(PanelStep.Open, state.Select(PanelInput.Mouse));
    }

    [Fact]
    public void ADoubleClickOpensTheWindowWhateverTheFirstClickDid()
    {
        var state = new PanelState();
        state.ButtonDown();
        Assert.Equal(PanelStep.Open, state.Select(PanelInput.Mouse));
        // The second press took the activation (the panel closed), then arrived as the double click, then its release.
        Assert.True(state.LostActivation(toTheIcon: true));
        Assert.Equal(PanelStep.OpenWindow, state.DoubleClick());
        Assert.False(state.IsOpen);
        Assert.Equal(PanelStep.Ignore, state.Select(PanelInput.Mouse));
        // If the release is never reported, the next press decides afresh.
        _ = state.DoubleClick();
        state.ButtonDown();
        Assert.Equal(PanelStep.Open, state.Select(PanelInput.Mouse));
    }

    [Fact]
    public void ClosingAClosedPanelIsNothing()
    {
        var state = new PanelState();
        Assert.False(state.Close());
        Assert.False(state.LostActivation(toTheIcon: true));
        // A deactivation of a panel that was not open owes no press an answer.
        Assert.Equal(PanelStep.Open, state.Select(PanelInput.Mouse));
    }

    [Theory]
    [InlineData(PanelClosed.Escape, true)]
    [InlineData(PanelClosed.Icon, true)]
    [InlineData(PanelClosed.LostActivation, false)]
    [InlineData(PanelClosed.MainWindow, false)]
    [InlineData(PanelClosed.Menu, false)]
    [InlineData(PanelClosed.Failed, false)]
    [InlineData(PanelClosed.Quit, false)]
    public void TheKeyboardGoesBackOnlyWhereNothingElseTookIt(PanelClosed reason, bool returns) => Assert.Equal(returns, PanelState.ReturnsFocus(reason));

    // ---- what the panel says

    private static Snapshot Queue(Action<JsonObject>? edit = null)
    {
        var status = JsonNode.Parse(Repository.Fixture("queue.json"))!.AsObject();
        edit?.Invoke(status);
        return StrictJson.Parse<Snapshot>(status.ToJsonString(), "status");
    }

    [Fact]
    public void ThePanelSaysWhatTheMacsPanelSaysOfTheSharedQueue()
    {
        var model = PanelModel.From(Queue(), null);
        // Running is the queue's mark: no word beside the counts, in Go's tone and with Go's sentence.
        Assert.False(model.ShowsStatusWord);
        Assert.Equal("Running", model.StatusWord);
        Assert.Equal(Tone.Positive, model.StatusTone);
        Assert.Equal("1 running · 1 lease · 1 waiting", model.ActiveText);
        Assert.Equal([1, 4], model.Running.Select(j => j.Id));
        Assert.Equal(0, model.MoreRunning);
        Assert.Equal(1, model.Waiting);
        Assert.Equal(["Over headroom", "Swap brake"], model.Notes.Select(n => n.Text));
        Assert.False(model.IsEmpty);
        Assert.Null(model.ErrorTitle);
        Assert.Equal("Agent Queue, 2 running, 1 waiting, over headroom, swap brake", model.Announcement);
    }

    [Fact]
    public void OnlyTheFirstFiveRunningJobsAreListedAndTheRestAreCounted()
    {
        var model = PanelModel.From(Queue(status =>
        {
            var jobs = status["jobs"]!.AsArray();
            var running = jobs.First(j => (int)j!["id"]! == 1)!;
            for (var id = 10; id < 18; id++)
            {
                var copy = JsonNode.Parse(running.ToJsonString())!.AsObject();
                copy["id"] = id;
                jobs.Add(copy);
            }
        }), null);
        Assert.Equal(PanelWords.RunningLimit, model.Running.Count);
        Assert.Equal(10 - PanelWords.RunningLimit, model.MoreRunning);
        Assert.Equal("5 more running", PanelWords.MoreRunning(5));
    }

    [Fact]
    public void ANoticeOfPausedStatesNamesThemInTheAnnouncementAndShowsTheWord()
    {
        var model = PanelModel.From(Queue(status =>
        {
            var queue = status["queue"]!.AsObject();
            queue["mark"] = "paused";
            queue["statusWord"] = "Paused";
            queue["tone"] = "caution";
        }), null);
        Assert.True(model.ShowsStatusWord);
        Assert.Equal("Paused", model.StatusWord);
        Assert.StartsWith("Agent Queue, paused, 2 running, 1 waiting", model.Announcement);
    }

    [Fact]
    public void AFailedReadIsUnavailableWithTheLastQueueKept()
    {
        var model = PanelModel.From(Queue(), "agent-heavy did not answer");
        Assert.True(model.ShowsStatusWord);
        Assert.Equal(("Unavailable", Tone.Critical), (model.StatusWord, model.StatusTone));
        Assert.Null(model.ActiveText);
        Assert.Empty(model.Notes);
        Assert.Equal(("Connection interrupted", "agent-heavy did not answer", "Showing the last received queue. Actions are disabled."), (model.ErrorTitle, model.ErrorMessage, model.ErrorNote));
        Assert.Equal(2, model.Running.Count);
        Assert.Equal("Agent Queue, 2 running, 1 waiting, queue unavailable", model.Announcement);
    }

    [Fact]
    public void AFailedFirstReadHasNoQueueToShow()
    {
        var model = PanelModel.From(null, "agent-heavy did not answer");
        Assert.False(model.HasSnapshot);
        Assert.Equal("Queue unavailable", model.ErrorTitle);
        Assert.Null(model.ErrorNote);
        Assert.Empty(model.Running);
        Assert.False(model.IsEmpty);
        Assert.Equal("Agent Queue, 0 running, 0 waiting, queue unavailable", model.Announcement);
    }

    [Fact]
    public void BeforeTheFirstReadItReadsIdle()
    {
        var model = PanelModel.From(null, null);
        Assert.Equal(("Idle", Tone.Neutral, true), (model.StatusWord, model.StatusTone, model.ShowsStatusWord));
        Assert.False(model.IsEmpty);
    }

    [Fact]
    public void NothingRunningOrWaitingIsTheEmptyState()
    {
        var model = PanelModel.From(Queue(status =>
        {
            var jobs = status["jobs"]!.AsArray();
            foreach (var job in jobs.Where(j => (string)j!["list"]! != "finished").ToList()) jobs.Remove(job);
        }), null);
        Assert.True(model.IsEmpty);
        Assert.Empty(model.Running);
    }

    [Fact]
    public void WhileTheHelpersStartTheAnnouncementIsTheIconsMenuLine()
    {
        var starting = PanelModel.From(null, null, new PanelStartup("Starting…", false));
        Assert.Equal("Agent Queue, Starting…", starting.Announcement);
        Assert.Equal("Starting…", starting.Startup!.Line);
        var failed = PanelModel.From(null, "no answer", new PanelStartup("The helpers on disk are build 8 but this app is build 7.", true));
        Assert.True(failed.Startup!.CanRetry);
        Assert.StartsWith("Agent Queue, The helpers", failed.Announcement);
    }

    [Fact]
    public void ASetupRequirementIsTheStartupLineTheIconsMenuShows()
    {
        // The supervisor's startup line carries a setup requirement (SetupWords.Tray*), so the panel and the menu say the same thing from the same line.
        var line = SetupWords.TrayAttention("A program holds the installation.");
        var model = PanelModel.From(null, null, new PanelStartup(line, false));
        Assert.Equal(line, model.Startup!.Line);
        Assert.Equal("Agent Queue, " + line, model.Announcement);
        Assert.Equal(line, TrayMenuItems.For(new PanelStartup(line, CanRetry: false))[0].Text);
    }

    [Fact]
    public void TheCountsAreWordedAsTheMacWordsThem()
    {
        Assert.Equal("1 job waiting", PanelWords.JobsWaiting(1));
        Assert.Equal("3 jobs waiting", PanelWords.JobsWaiting(3));
        Assert.Equal("2 failed recently", PanelWords.FailedRecently(2));
        Assert.Equal("Open job #101 in Agent Queue", PanelWords.OpenJob(101));
    }

    [Fact]
    public void ThePanelsWordsAreStillTheMacsWords()
    {
        // The words are read from the Mac's panel itself, so a change there fails here until the Windows panel follows.
        var swift = File.ReadAllText(Path.Combine(Repository.Root, "native", "MenuBar", "MenuBarPanel.swift"));
        foreach (var fragment in new[]
        {
            $"static let runningLimit = {PanelWords.RunningLimit}",
            "\\(running.count - Self.runningLimit) more running",
            "\"Open job #\\(job.id) in Agent Queue\"",
            "\"1 job waiting\" : \"\\(store.waiting.count) jobs waiting\"",
            "\"\\(failed) failed recently\"",
            PanelWords.ShowWaiting,
            PanelWords.ShowFinished,
            $"Text(\"{PanelWords.Title}\")",
            $".help(\"{PanelWords.Settings}\")",
            $"SectionHeader(title: \"{PanelWords.Running}\"",
            $"Button(\"{CommandWords.OpenWindow}\")",
        })
        {
            Assert.Contains(fragment, swift);
        }
        var components = File.ReadAllText(Path.Combine(Repository.Root, "native", "Components", "Theme.swift"));
        Assert.Contains($"static let unavailable = \"{PanelWords.Unavailable}\"", components);
        Assert.Contains($"static let idle = \"{PanelWords.Idle}\"", components);
        var banners = File.ReadAllText(Path.Combine(Repository.Root, "native", "Queue", "JobRows.swift"));
        Assert.Contains($"\"{PanelWords.QueueUnavailable}\"", banners);
        Assert.Contains($"\"{PanelWords.ConnectionInterrupted}\"", banners);
        Assert.Contains($"\"{PanelWords.ShowingLast}\"", banners);
    }

    // ---- the icon's menu, which the native menu and the themed one are both drawn from

    [Fact]
    public void TheIconsMenuIsTheItemsWordsOrderAndEnabledStatesItHasToday()
    {
        var items = TrayMenuItems.For(new PanelStartup("", CanRetry: false));
        Assert.Equal(["Open Agent Queue", "Settings…\tCtrl+,", "Report a Problem…", "", "Quitting stops the queue. Running jobs continue; the queue reopens paused if any were active.", "Quit Agent Queue"], items.Select(i => i.Kind == TrayMenuKind.Separator ? "" : i.Label));
        Assert.Equal([TrayMenuKind.OpenWindow, TrayMenuKind.Settings, TrayMenuKind.Report, TrayMenuKind.Separator, TrayMenuKind.QuitNote, TrayMenuKind.Quit], items.Select(i => i.Kind));
        // The quit explanation is a disabled note, as on the Mac; everything else can be chosen.
        Assert.Equal([true, true, true, true, false, true], items.Select(i => i.Enabled));
        Assert.Equal("Ctrl+,", items[1].Shortcut);
    }

    [Fact]
    public void TheStartupLineSitsAboveTheItemsAsADisabledNoteWithRetryOnlyForAFailure()
    {
        var starting = TrayMenuItems.For(new PanelStartup("Starting…", CanRetry: false));
        Assert.Equal([TrayMenuKind.Startup, TrayMenuKind.Separator, TrayMenuKind.OpenWindow], starting.Take(3).Select(i => i.Kind));
        Assert.False(starting[0].Enabled);
        var failed = TrayMenuItems.For(new PanelStartup("The helpers on disk are build 8 but this app is build 7.", CanRetry: true));
        Assert.Equal([TrayMenuKind.Startup, TrayMenuKind.Retry, TrayMenuKind.Separator, TrayMenuKind.OpenWindow], failed.Take(4).Select(i => i.Kind));
        Assert.Equal("Retry", failed[1].Text);
        Assert.True(failed[1].Enabled);
    }

    [Fact]
    public void AQuitThatWaitsForTheHelpersOffersOnlyStopWaiting()
    {
        var finishing = PanelStartup.From(Supervision.Startup.Ready, "", canStopWaiting: true);
        Assert.Equal((PanelStartup.Finishing, "Stop waiting"), (finishing.Line, finishing.Action));
        var items = TrayMenuItems.For(finishing);
        Assert.Equal([TrayMenuKind.Startup, TrayMenuKind.StopWaiting, TrayMenuKind.Separator, TrayMenuKind.QuitNote], items.Select(i => i.Kind));
        Assert.Equal([false, true, true, false], items.Select(i => i.Enabled));
    }

    [Fact]
    public void TheStartupLineHasOneActionAtMost()
    {
        Assert.Equal(("Starting…", null), Line(Supervision.Startup.Starting, "Starting…"));
        Assert.Equal(("No queue.", "Retry"), Line(Supervision.Startup.Failed, "No queue."));
        Assert.Equal(("", null), Line(Supervision.Startup.Ready, ""));

        static (string, string?) Line(Supervision.Startup state, string message)
        {
            var line = PanelStartup.From(state, message, canStopWaiting: false);
            return (line.Line, line.Action);
        }
    }

    [Fact]
    public void TheQuitExplanationIsTheMacs()
    {
        var swift = File.ReadAllText(Path.Combine(Repository.Root, "native", "Shell", "QueueAppAction.swift"));
        Assert.Contains($"static let quitExplanation = \"{TrayMenuItems.QuitExplanation}\"", swift);
    }

    // ---- where the keyboard goes when what holds it goes

    [Fact]
    public void AJobThatEndsGivesTheKeyboardToTheRowThatTakesItsPlaceElseTheOneBefore()
    {
        Assert.Equal(4, PanelKeyboard.Row([1, 4, 9], 1, [4, 9]));
        Assert.Equal(9, PanelKeyboard.Row([1, 4, 9], 4, [1, 9]));
        Assert.Equal(4, PanelKeyboard.Row([1, 4, 9], 9, [1, 4]));
        Assert.Null(PanelKeyboard.Row([1], 1, []));
    }

    [Fact]
    public void AJobThatStaysKeepsTheKeyboardWhileAnotherEnds()
    {
        Assert.Equal(4, PanelKeyboard.Row([1, 4, 9], 4, [1, 4]));
        Assert.Equal(4, PanelKeyboard.Row([1, 4, 9], 4, [4, 9, 12]));
    }

    [Fact]
    public void ACountThatStaysKeepsTheKeyboardAndOneThatGoesGivesItToTheOther()
    {
        // The failed count appears while the waiting count has the keyboard: it stays on Waiting.
        Assert.Equal(PanelStop.Waiting, PanelKeyboard.Count(PanelStop.Waiting, waiting: true, failed: true));
        Assert.Equal(PanelStop.Failed, PanelKeyboard.Count(PanelStop.Waiting, waiting: false, failed: true));
        Assert.Equal(PanelStop.Waiting, PanelKeyboard.Count(PanelStop.Failed, waiting: true, failed: false));
        Assert.Equal(PanelStop.Open, PanelKeyboard.Count(PanelStop.Failed, waiting: false, failed: false));
        Assert.Equal(PanelStop.Open, PanelKeyboard.Count(PanelStop.Waiting, waiting: false, failed: false));
    }
}
