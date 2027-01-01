using AgentQueue.Core.Contract;
using Microsoft.UI.Xaml;
using Microsoft.UI.Xaml.Controls;

namespace AgentQueue.Pages;

/// <summary>
/// The confirmation Go asks for before it accepts an action (<see cref="Confirm"/>): the Queue page's and the quick panel's, so the two cannot word or behave differently.
/// It names the job it is about, and a destructive button is never the default: Escape and Enter both keep the job.
/// </summary>
internal static class ConfirmDialog
{
    public static ContentDialog Create(XamlRoot root, Confirm confirm, bool destructive, Job? job)
    {
        var content = Ui.Column(Ui.Space(2));
        if (job is not null)
        {
            content.Children.Add(Ui.Text(job.Title, "BodyStrongTextBlockStyle"));
            var where = string.Join(" / ", new[] { job.Project, job.Branch }.Where(t => t.Length > 0));
            if (where.Length > 0) content.Children.Add(Ui.Secondary(where, caption: false));
            content.Children.Add(Ui.Text($"Job #{job.Id} · {job.StatusWord}", tone: Ui.ToneStyle(job.Tone)));
        }
        content.Children.Add(Ui.Text(confirm.Body));
        // Why the button is off, once the job has changed under the open question; last, and hidden until then.
        var why = Ui.Secondary("", caption: false);
        why.Visibility = Visibility.Collapsed;
        content.Children.Add(why);
        var dialog = new ContentDialog
        {
            XamlRoot = root,
            Title = confirm.Title,
            Content = content,
            PrimaryButtonText = confirm.Action,
            CloseButtonText = confirm.Decline,
            DefaultButton = ContentDialogButton.Close,
        };
        if (destructive)
        {
            dialog.PrimaryButtonStyle = Ui.Style("AqDestructiveButtonStyle");
            Ui.MakeDestructive(dialog);
        }
        return dialog;
    }

    /// <summary>
    /// Follows the job while its question is open: <paramref name="unavailable"/> turns the action button off and says why (<see cref="AgentQueue.Core.Shell.OpenQuestion"/>);
    /// null turns it on again. A button that held the keyboard hands it to the one that keeps the job first.
    /// </summary>
    public static void Follow(ContentDialog dialog, string? unavailable)
    {
        var why = (TextBlock)((StackPanel)dialog.Content).Children[^1];
        var changed = dialog.IsPrimaryButtonEnabled == (unavailable is not null) || why.Text != (unavailable ?? "");
        if (!changed) return;
        if (unavailable is not null && dialog.XamlRoot is { } root && Ui.FindPart(dialog, "PrimaryButton") is Button primary && Ui.FindPart(dialog, "CloseButton") is Button keep)
            _ = FocusHandoff.Hand(FocusHandoff.Held(root), primary, staysUsable: false, () => keep);
        dialog.IsPrimaryButtonEnabled = unavailable is null;
        why.Text = unavailable ?? "";
        why.Visibility = why.Text.Length > 0 ? Visibility.Visible : Visibility.Collapsed;
        if (why.Text.Length > 0 && dialog.IsLoaded) Announce.Say(why, why.Text, refusal: true);
    }
}
