using Microsoft.UI.Xaml;
using Microsoft.UI.Xaml.Automation;
using Microsoft.UI.Xaml.Controls;
using Microsoft.UI.Xaml.Media;

namespace AgentQueue.Pages;

/// <summary>The question after a crash (the Mac's alert): what would be reported, and Report… or Not Now. Nothing is sent by the app.</summary>
internal static class CrashReportDialog
{
    public const string Title = "Agent Queue quit unexpectedly. Report it?";
    public const string Explanation = "This summary was redacted on your computer. Report… replaces the clipboard with the full redacted report, to paste into the GitHub issue form that opens. You review the form before posting. Nothing is sent automatically.";
    public const string Report = "Report…", NotNow = "Not Now", SummaryName = "Crash summary";

    public const string CopyFailedTitle = "Could not copy the report";
    public const string CopyFailedBody = "The clipboard still holds what it held, so do not paste it into the form. The form opens with the summary only.";
    public const string OpenForm = "Open the Form";

    public static ContentDialog CopyFailed(XamlRoot root) => new() { XamlRoot = root, Title = CopyFailedTitle, Content = Ui.Text(CopyFailedBody), CloseButtonText = OpenForm, DefaultButton = ContentDialogButton.Close };

    public static ContentDialog Create(XamlRoot root, string summary)
    {
        var text = Ui.Named(new TextBox
        {
            IsReadOnly = true, AcceptsReturn = true, TextWrapping = TextWrapping.NoWrap, MaxHeight = 200,
            FontFamily = new FontFamily("Cascadia Mono, Consolas"), FontSize = 11,
        }, SummaryName);
        ScrollViewer.SetHorizontalScrollBarVisibility(text, ScrollBarVisibility.Auto);
        ScrollViewer.SetVerticalScrollBarVisibility(text, ScrollBarVisibility.Auto);
        text.Text = summary;
        var content = Ui.Column(Ui.Space(3));
        content.Children.Add(Ui.Text(Explanation));
        content.Children.Add(text);
        var dialog = new ContentDialog
        {
            XamlRoot = root,
            Title = Title,
            Content = content,
            PrimaryButtonText = Report,
            CloseButtonText = NotNow,
            DefaultButton = ContentDialogButton.Primary,
        };
        // The keyboard starts on Report, not in the text box that happens to come first, so that a screen reader starts at the question.
        dialog.Opened += (_, _) => _ = (Ui.FindPart(dialog, "PrimaryButton") as Button)?.Focus(FocusState.Programmatic);
        return dialog;
    }

#if TEST_HOOKS
    /// <summary>Presses a dialog's button through its UI Automation provider, as a screen reader's activate does.</summary>
    public static void Press(ContentDialog dialog, string part) => _ = dialog.DispatcherQueue.TryEnqueue(() =>
    {
        if (Ui.FindPart(dialog, part) is Button button) new Microsoft.UI.Xaml.Automation.Peers.ButtonAutomationPeer(button).Invoke();
    });
#endif
}
