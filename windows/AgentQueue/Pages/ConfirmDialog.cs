using AgentQueue.Core.Contract;
using AgentQueue.Core.Shell;
using AgentQueue.Status;
using Microsoft.UI.Xaml;
using Microsoft.UI.Xaml.Controls;
using Microsoft.UI.Xaml.Input;

namespace AgentQueue.Pages;

/// <summary>
/// The confirmation Go asks for before it accepts an action (<see cref="Confirm"/>): the Queue page's and the quick panel's, so the two cannot word or behave differently.
/// It names the job it is about, a destructive button is never the default (Escape and Enter both keep the job), and it follows the queue while it is open.
/// </summary>
internal static class ConfirmDialog
{
    // The texts that are rewritten when the job changes under the question; a dialog carries its own in its Tag.
    private sealed record Parts(TextBlock Name, TextBlock Where, TextBlock Status, TextBlock Body, TextBlock Why)
    {
        public QuestionPress Press { get; } = new();
    }

    public static ContentDialog Create(XamlRoot root, Confirm confirm, bool destructive, Job? job)
    {
        var parts = new Parts(Ui.Text("", "BodyStrongTextBlockStyle"), Ui.Secondary("", caption: false), Ui.Text(""), Ui.Text(confirm.Body), Ui.Secondary("", caption: false));
        var content = Ui.Column(Ui.Space(2));
        foreach (var part in new[] { parts.Name, parts.Where, parts.Status, parts.Body, parts.Why }) content.Children.Add(part);
        parts.Why.Visibility = Visibility.Collapsed;
        ShowJob(parts, job);
        var dialog = new ContentDialog
        {
            XamlRoot = root,
            Title = confirm.Title,
            Content = content,
            Tag = parts,
            PrimaryButtonText = confirm.Action,
            CloseButtonText = confirm.Decline,
            DefaultButton = ContentDialogButton.Close,
        };
        if (destructive)
        {
            dialog.PrimaryButtonStyle = Ui.Style("AqDestructiveButtonStyle");
            Ui.MakeDestructive(dialog);
        }
        // Any press on the dialog is noted: a click on the action button began with one on it. The buttons mark these handled, so the pointer is asked for anyway.
        dialog.AddHandler(UIElement.PointerPressedEvent, new PointerEventHandler((_, _) => parts.Press.Begins()), handledEventsToo: true);
        // The key on its way down to the button: Enter clicks inside the button's own KeyDown, before that event comes back up to the dialog (Space and GamepadA
        // click on release).
        dialog.PreviewKeyDown += (_, args) =>
        {
            // A held key repeats, and a repeat is not a new press.
            if (args.Key is Windows.System.VirtualKey.Space or Windows.System.VirtualKey.Enter or Windows.System.VirtualKey.GamepadA && !args.KeyStatus.WasKeyDown) parts.Press.Begins();
        };
        dialog.PrimaryButtonClick += (_, args) => args.Cancel = !parts.Press.Counts();
        return dialog;
    }

    /// <summary>
    /// Shows the question and answers whether it was accepted. While it is open it follows <paramref name="monitor"/> on its own, whatever page is behind it:
    /// <paramref name="now"/> says what the question is about in the last snapshot.
    /// </summary>
    public static async Task<bool> AskAsync(ContentDialog dialog, QueueMonitor monitor, Func<Snapshot, Asked> now)
    {
        void Changed()
        {
            if (monitor.Latest is not { } latest) return;
            var asked = now(latest);
            Follow(dialog, monitor.Error is { } error ? asked with { Unavailable = error } : asked);
        }
        monitor.Changed += Changed;
        try
        {
            // A read between the press and this question may already have changed the job.
            Changed();
            return await DialogGate.ShowAsync(dialog) == ContentDialogResult.Primary;
        }
        finally
        {
            monitor.Changed -= Changed;
        }
    }

    /// <summary>
    /// Brings the question up to date. Other words, or a button that turns off, put the keyboard on the button that keeps things as they are and are said; a press
    /// that was under way does not count for what is shown after it (<see cref="QuestionPress"/>).
    /// </summary>
    private static void Follow(ContentDialog dialog, Asked asked)
    {
        var parts = (Parts)dialog.Tag;
        var reworded = asked.Words is { } words
            && (!Equals(dialog.Title, words.Title) || parts.Body.Text != words.Body || dialog.PrimaryButtonText != words.Action || dialog.CloseButtonText != words.Decline);
        var why = asked.Unavailable ?? "";
        var turnedOff = dialog.IsPrimaryButtonEnabled && asked.Unavailable is not null;
        var newReason = why.Length > 0 && parts.Why.Text != why;
        if ((reworded || turnedOff) && dialog.XamlRoot is { } root && Ui.FindPart(dialog, "PrimaryButton") is Button primary && Ui.FindPart(dialog, "CloseButton") is Button keep)
            _ = FocusHandoff.Hand(FocusHandoff.Held(root), primary, staysUsable: false, () => keep);
        if (reworded || dialog.IsPrimaryButtonEnabled != (asked.Unavailable is null)) parts.Press.Changed();
        ShowJob(parts, asked.Job);
        if (asked.Words is { } now)
        {
            dialog.Title = now.Title;
            parts.Body.Text = now.Body;
            dialog.PrimaryButtonText = now.Action;
            dialog.CloseButtonText = now.Decline;
        }
        dialog.IsPrimaryButtonEnabled = asked.Unavailable is null;
        parts.Why.Text = why;
        parts.Why.Visibility = why.Length > 0 ? Visibility.Visible : Visibility.Collapsed;
        var said = string.Join(" ", new[] { reworded ? $"{dialog.Title} {parts.Body.Text}" : "", newReason ? why : "" }.Where(t => t.Length > 0));
        if (said.Length > 0 && dialog.IsLoaded) Announce.Say(parts.Why.Visibility == Visibility.Visible ? parts.Why : parts.Body, said, refusal: true);
    }

    private static void ShowJob(Parts parts, Job? job)
    {
        var where = job is null ? "" : string.Join(" / ", new[] { job.Project, job.Branch }.Where(t => t.Length > 0));
        parts.Name.Text = job?.Title ?? "";
        parts.Where.Text = where;
        parts.Status.Text = job is null ? "" : $"Job #{job.Id} · {job.StatusWord}";
        if (job is not null) parts.Status.Style = Ui.ToneStyle(job.Tone);
        parts.Name.Visibility = parts.Status.Visibility = job is null ? Visibility.Collapsed : Visibility.Visible;
        parts.Where.Visibility = where.Length > 0 ? Visibility.Visible : Visibility.Collapsed;
    }

#if TEST_HOOKS
    /// <summary>A press that begins on the question now, as the handlers above note one: nothing can hold a real button down from inside the process.</summary>
    public static void PressBegins(ContentDialog dialog) => ((Parts)dialog.Tag).Press.Begins();

    /// <summary>What the dialog says of the job and why its button is off, which the proof reads.</summary>
    public static (string Status, string Body, string Why) Says(ContentDialog dialog) =>
        dialog.Tag is Parts parts ? (parts.Status.Text, parts.Body.Text, parts.Why.Visibility == Visibility.Visible ? parts.Why.Text : "") : ("", "", "");
#endif
}
