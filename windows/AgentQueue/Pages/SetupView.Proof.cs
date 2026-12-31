#if TEST_HOOKS
using AgentQueue.Core.Contract;
using AgentQueue.Core.Shell;
using AgentQueue.Core.Supervision;
using Microsoft.UI.Xaml;
using Microsoft.UI.Xaml.Automation;
using Microsoft.UI.Xaml.Automation.Peers;
using Microsoft.UI.Xaml.Automation.Provider;
using Microsoft.UI.Xaml.Controls;
using Microsoft.UI.Xaml.Input;
using Microsoft.UI.Xaml.Media;
using static AgentQueue.Pages.ProofKit;

namespace AgentQueue.Pages;

internal sealed partial class SetupView
{
    private readonly TaskCompletionSource firstResult = new(TaskCreationOptions.RunContinuationsAsynchronously);
    private TaskCompletionSource? nextResult;

    partial void Seen(SetupState next)
    {
        if (next.Kind == SetupKind.Checking) return;
        firstResult.TrySetResult();
        nextResult?.TrySetResult();
    }

    private static void Press(Button button) =>
        ((IInvokeProvider)FrameworkElementAutomationPeer.CreatePeerForElement(button).GetPattern(PatternInterface.Invoke)).Invoke();

    private Button? Named(string name) => AllButtons(this).FirstOrDefault(b => AutomationProperties.GetName(b) == name);

    private static IEnumerable<Button> AllButtons(DependencyObject root)
    {
        for (var i = 0; i < VisualTreeHelper.GetChildrenCount(root); i++)
        {
            var child = VisualTreeHelper.GetChild(root, i);
            if (child is Button button) yield return button;
            foreach (var inner in AllButtons(child)) yield return inner;
        }
    }

    /// <summary>
    /// The page's proof, through its real controls and UI Automation, over the answers Go wrote (<c>setup-next-windows-ask.json</c> and <c>-none.json</c>), swapped
    /// under the recorded check: the Mac's title, line and headline, each requirement's words, the keyboard's order and where it starts, the recoveries (and a
    /// refused one told once), Check again between the two answers with the result announced and the keyboard left where it was, Done, and the contrast of what is read.
    /// </summary>
    internal async Task<PageProof> ProveAsync(string start, Action<string> use, Func<bool> visible, Action reopen, Func<Task> keyboardSettled, Func<Task<(bool Ok, string Seen)>> fromNavigation)
    {
        var checks = new Dictionary<string, bool>();
        var seen = new Dictionary<string, string>();
        string? error = null;
        try
        {
            await ProveStepsAsync(start, use, visible, reopen, keyboardSettled, fromNavigation, checks, seen);
        }
        catch (Exception failureOfProof)
        {
            error = failureOfProof.ToString();
        }
        return new PageProof(checks, seen, error);
    }

    private async Task<SetupState> AgainAsync(string file, Action<string> use)
    {
        use(file);
        nextResult = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        Press(againButton);
        await Bounded(nextResult.Task, "the answer to Check again");
        // The page takes presses again once the check has ended, which is just after its answer is shown.
        if (check is { } pressed) await Bounded(pressed, "the check to end");
        UpdateLayout();
        return state;
    }

    private async Task ProveStepsAsync(string start, Action<string> use, Func<bool> visible, Action reopen, Func<Task> keyboardSettled, Func<Task<(bool Ok, string Seen)>> fromNavigation, Dictionary<string, bool> checks, Dictionary<string, string> seen)
    {
        void Check(string what, bool ok) => checks[what] = ok;
        var directory = Path.GetDirectoryName(start)!;
        var askFile = Path.Combine(directory, "setup-next-windows-ask.json");
        var noneFile = Path.Combine(directory, "setup-next-windows-none.json");
        var startedAsking = Path.GetFileName(start) == Path.GetFileName(askFile);
        var recorded = (RecordingDesktop)desktop;
        var wanted = SetupAnswer.Parse(File.ReadAllText(askFile)).Issues![0];
        await Bounded(firstResult.Task, "the first answer");
        // The keyboard is given to the page when it arrives, once the window is active and the page laid out (FocusWish): wait for that to settle, bounded, and look.
        await Bounded(keyboardSettled(), "the keyboard to be given to the page");
        UpdateLayout();
        Check("the page is up for the answer it was started with", visible());
        var arrivalWanted = state.Kind == SetupKind.Ready ? doneButton : againButton;
        seen["arrival focus"] = Describe(FocusManager.GetFocusedElement(XamlRoot));
        Check("on arrival the keyboard is on Check again, or on Done once all is well", ReferenceEquals(FocusManager.GetFocusedElement(XamlRoot), arrivalWanted));

        // The requirements, as Go worded them.
        if (state.Kind != SetupKind.Attention) await AgainAsync(askFile, use);
        var text = AllText(this);
        seen["page text"] = string.Join(" | ", text);
        Check("the Mac's title, the line under it and its headline are on the page, in the Mac's words", new[] { SetupWords.Title, SetupWords.Subtitle, SetupWords.Review }.All(text.Contains));
        Check("the requirement's title, reason and file are Go's, as written", new[] { wanted.Title, wanted.Detail, wanted.Path! }.All(text.Contains));
        Check("the title and the line under it come before the headline, then the requirement", text.IndexOf(SetupWords.Title) < text.IndexOf(SetupWords.Subtitle) && text.IndexOf(SetupWords.Subtitle) < text.IndexOf(SetupWords.Review) && text.IndexOf(SetupWords.Review) < text.IndexOf(wanted.Title));
        Check("nothing in all-good words is on the page while a requirement is", !text.Contains(SetupWords.Ready) && doneButton.Visibility == Visibility.Collapsed);
        Check("no sentence names the Mac or what only macOS asks", !text.Any(t => t.Contains("macOS", StringComparison.Ordinal) || t.Contains("Finder", StringComparison.Ordinal) || t.Contains("Applications", StringComparison.Ordinal)));

        // As UI Automation reads it.
        var card = issues.Children.OfType<Border>().Single().Child;
        var peer = FrameworkElementAutomationPeer.CreatePeerForElement(card);
        Check("a requirement is one group to a screen reader, named for its title and reason", peer.GetAutomationControlType() == AutomationControlType.Group && peer.GetName() == SetupWords.IssueName(wanted.Title, wanted.Detail));
        Check("the buttons are named for what they say", new[] { SetupWords.Quit, SetupWords.CheckAgain }.All(n => Named(n) is not null) && wanted.Actions.All(a => Named(a.Title) is not null));
        Check("Check again is the accent button while a requirement is up", againButton.Style == Ui.Style("AccentButtonStyle"));
        var order = TabOrder(this, Named(wanted.Actions[0].Title)!);
        seen["tab order"] = string.Join(" > ", order);
        Check("Tab walks the requirement's recoveries, then Quit, then Check again", order.SequenceEqual(wanted.Actions.Select(a => "button " + a.Title).Concat(["button " + SetupWords.Quit, "button " + SetupWords.CheckAgain])));
        // Showing the very same state again redraws nothing (a helper line is no reason to rebuild what has the keyboard), and the helpers running offer Done.
        var cards = issues.Children.ToArray();
        var attention = state;
        var told = Announce.Log.Count;
        Show(attention, canDismiss: false);
        Check("the same state shown again rebuilds no card and says nothing", issues.Children.SequenceEqual(cards) && Announce.Log.Count == told);
        Show(attention, canDismiss: true);
        Check("with the helpers running Done is offered over a requirement, and is not the accent button", doneButton.Visibility == Visibility.Visible && doneButton.Style != Ui.Style("AccentButtonStyle") && issues.Children.SequenceEqual(cards));
        Show(attention, canDismiss: false);
        Check("without them it is not", doneButton.Visibility == Visibility.Collapsed);
        // A check that could not answer offers the one recovery that may help.
        Show(new SetupState(SetupKind.Unavailable, SetupWords.CouldNotCheck("agent-heavy.exe is gone"), []), canDismiss: false);
        var download = Named(SetupWords.DownloadRelease);
        Check("an unavailable check says why and offers Download current release", download is not null && AllText(this).Contains(SetupWords.Unavailable) && AllText(this).Any(t => t.Contains("agent-heavy.exe is gone", StringComparison.Ordinal)));
        // A build that differs, and the helpers that could not be started, have their own headline and offer no reinstall.
        Show(new SetupState(SetupKind.Mismatch, "The helpers on disk are build 8 but this app is build 7.", []), canDismiss: false);
        Check("a build that differs says so, in the update's words, and offers no download", AllText(this).Contains(SetupWords.Mismatch) && Named(SetupWords.DownloadRelease) is null && Named(SetupWords.CheckAgain) is not null);
        Show(new SetupState(SetupKind.NotStarted, SetupWords.NotStarted, []), canDismiss: false);
        Check("helpers that could not be started say so and offer no download", AllText(this).Contains(SetupWords.NotStarted) && Named(SetupWords.DownloadRelease) is null);
        Show(attention, canDismiss: false);
        cards = issues.Children.ToArray(); // the cards of the requirement, drawn again after the other state

        // The recoveries only open something.
        recorded.Requests.Clear();
        Press(Named("Show affected file")!);
        Press(Named("Download current release")!);
        Check("Show affected file reveals the file Go named, and Download current release opens the releases page", recorded.Requests.SequenceEqual([("reveal-program", wanted.Path!), ("open-address", SetupWords.ReleasesUrl)]));
        recorded.RefuseNext = "Explorer did not start.";
        var said = Announce.Log.Count;
        Press(Named("Show affected file")!);
        var sentence = "Cannot open that: Explorer did not start.";
        Check("a recovery Windows refuses is told in words, once, and the requirement stays", local.Text == sentence && Announce.Log.Count == said + 1 && Announce.Log[^1] == sentence && state.Kind == SetupKind.Attention);
        var counted = Announce.Log.Count;
        Render();
        Check("a redraw says nothing again", Announce.Log.Count == counted);

        // A person who presses Check again is told the result, even when it is the same one; the page was not rebuilt for it.
        var beforePress = Announce.Log.Count;
        var sameAgain = await AgainAsync(askFile, use);
        Check("Check again over the same requirement tells the result again and keeps the card", ReferenceEquals(sameAgain, attention) && Announce.Log.Count == beforePress + 1 && issues.Children.SequenceEqual(cards));

        // Between the two answers.
        var announcedBefore = Announce.Log.Count(m => m == SetupWords.Ready);
        var after = await AgainAsync(noneFile, use);
        var good = AllText(this);
        seen["all good text"] = string.Join(" | ", good);
        Check("Check again over an all-clear says so in words and offers Done", after.Kind == SetupKind.Ready && good.Contains(SetupWords.Ready) && good.Contains(SetupWords.ReadyDetail) && !good.Contains(wanted.Title) && doneButton.Visibility == Visibility.Visible);
        Check("the result is announced to a screen reader, once", Announce.Log[^1] == SetupWords.Ready && Announce.Log.Count(m => m == SetupWords.Ready) == announcedBefore + 1);
        Check("the keyboard stayed on the button that was pressed", ReferenceEquals(FocusManager.GetFocusedElement(XamlRoot), againButton));
        Check("Done is the accent button and a failed recovery's line went", doneButton.Style == Ui.Style("AccentButtonStyle") && againButton.Style != Ui.Style("AccentButtonStyle") && local.Visibility == Visibility.Collapsed);
        Check("Tab walks Quit, Check again, Done", TabOrder(this, quitButton).SequenceEqual(["button " + SetupWords.Quit, "button " + SetupWords.CheckAgain, "button " + SetupWords.Done]));

        // Contrast, in this theme, of every sentence read (WCAG 1.4.3).
        var under = Resolve((SolidColorBrush)Ui.Resources["SolidBackgroundFillColorBaseBrush"], new Rgba(0, 0, 0));
        var surface = Resolve((SolidColorBrush)Ui.Resources["CardBackgroundFillColorDefaultBrush"], under);
        var ratios = new Dictionary<string, double> { ["headline good"] = Contrast.Ratio(Resolve(headline.Foreground, under), under), ["detail line"] = Contrast.Ratio(Resolve(note.Foreground, under), under) };
        await AgainAsync(askFile, use);
        ratios["headline caution"] = Contrast.Ratio(Resolve(headline.Foreground, under), under);
        foreach (var block in AllBlocks(issues)) ratios["requirement " + block.Text[..Math.Min(12, block.Text.Length)]] = Contrast.Ratio(Resolve(block.Foreground, surface), surface);
        seen["text contrast"] = string.Join(", ", ratios.Select(r => FormattableString.Invariant($"{r.Key} {r.Value:0.00}")));
        Check("every sentence is at least 4.5:1 against what it is drawn on", ratios.Values.All(r => r >= 4.5));

        // Done hides the page and the window can bring it back; the all-good page is shown again for the capture.
        if (!startedAsking)
        {
            await AgainAsync(noneFile, use);
            Press(doneButton);
            Check("Done takes the page down", !visible());
            reopen();
            UpdateLayout();
            Check("asking for the page again brings it back with the answer it had", visible() && state.Kind == SetupKind.Ready);
        }
        else
        {
            await AgainAsync(askFile, use);
        }
        // A page that arrives while the keyboard is in the navigation view, which it then hides, still takes the keyboard.
        var (arrived, arrivedSeen) = await fromNavigation();
        seen["arrival from the navigation view"] = arrivedSeen;
        Check("a page that arrives while the keyboard is in the navigation view takes it", arrived && visible());
        _ = FocusPrimary();
        UpdateLayout();
    }

    private static IEnumerable<TextBlock> AllBlocks(DependencyObject root)
    {
        for (var i = 0; i < VisualTreeHelper.GetChildrenCount(root); i++)
        {
            var child = VisualTreeHelper.GetChild(root, i);
            if (child is TextBlock { Text.Length: > 0, Visibility: Visibility.Visible } block) yield return block;
            foreach (var inner in AllBlocks(child)) yield return inner;
        }
    }

    // Where a part of the page is in the window, in the pixels of a capture of it: the launch check looks inside these for a drawn page, which a sparse all-good page
    // needs, because one colour covers most of it. A part that is not on screen has no region.
    private object[] Regions()
    {
        var scale = XamlRoot.RasterizationScale;
        object? Region(string name, FrameworkElement part)
        {
            if (part.Visibility != Visibility.Visible || part.ActualWidth <= 0 || part.ActualHeight <= 0) return null;
            var box = part.TransformToVisual(XamlRoot.Content).TransformBounds(new Windows.Foundation.Rect(0, 0, part.ActualWidth, part.ActualHeight));
            return new { name, x = (int)Math.Round(box.X * scale), y = (int)Math.Round(box.Y * scale), width = (int)Math.Round(box.Width * scale), height = (int)Math.Round(box.Height * scale) };
        }
        var parts = new List<(string, FrameworkElement)> { ("headline", headline), ("note", note) };
        parts.AddRange(AllButtons(this).Select(b => (AutomationProperties.GetName(b), (FrameworkElement)b)));
        return [.. parts.Select(p => Region(p.Item1, p.Item2)).OfType<object>()];
    }

    /// <summary>What the page shows, for the report.</summary>
    internal Dictionary<string, object?> Shown()
    {
        UpdateLayout();
        return new()
        {
            ["regions"] = Regions(),
            ["headline"] = headline.Text,
            ["note"] = note.Visibility == Visibility.Visible ? note.Text : "",
            ["kind"] = state.Kind.ToString(),
            ["issues"] = issues.Children.OfType<Border>().Select(b => AutomationProperties.GetName(b.Child)).ToArray(),
            ["buttons"] = AllButtons(this).Where(b => b.Visibility == Visibility.Visible).Select(b => AutomationProperties.GetName(b)).ToArray(),
            ["checking"] = ring.Visibility == Visibility.Visible,
            ["focus"] = Describe(FocusManager.GetFocusedElement(XamlRoot)),
        };
    }
}
#endif
