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
}
