using AgentQueue.Core.Contract;
using Microsoft.UI.Xaml;
using Microsoft.UI.Xaml.Automation.Peers;
using Microsoft.UI.Xaml.Controls;

namespace AgentQueue.Pages;

/// <summary>
/// A sentence with a symbol before it, in a tone: the Mac's <c>NoticeLine</c> (a warning triangle in the caution tone, a check mark in a quiet one).
/// The sentence is selectable text, so it can be copied, and the symbol repeats what the color says, so a contrast theme (which draws every
/// tone in the window text color) loses nothing. It is hidden while it has nothing to say.
/// </summary>
internal sealed class NoticeLine : Grid
{
    public const string Warning = "\uE7BA", Done = "\uE930"; // Segoe MDL2 Assets and Segoe Fluent Icons: Warning, Completed

    private readonly FontIcon icon = new() { FontSize = 14, VerticalAlignment = VerticalAlignment.Top, Margin = new Thickness(0, 3, 0, 0) };
    private readonly TextBlock text = Ui.Text("");

    public NoticeLine()
    {
        ColumnSpacing = Ui.Space(2);
        ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
        ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        text.IsTextSelectionEnabled = true;
        Microsoft.UI.Xaml.Automation.AutomationProperties.SetAccessibilityView(icon, Microsoft.UI.Xaml.Automation.Peers.AccessibilityView.Raw);
        Children.Add(icon);
        SetColumn(text, 1);
        Children.Add(text);
        Visibility = Visibility.Collapsed;
    }

    public string Text => text.Text;

    /// <summary>The text itself, which a screen reader reaches and the announcement is raised from.</summary>
    public TextBlock Label => text;

    public void Show(string message, Tone tone = Tone.Caution, string glyph = Warning)
    {
        text.Text = message;
        text.Style = Ui.ToneStyle(tone);
        icon.Glyph = glyph;
        icon.Foreground = text.Foreground;
        Visibility = Visibility.Visible;
    }

    public void Hide()
    {
        text.Text = "";
        Visibility = Visibility.Collapsed;
    }

    /// <summary>Tells a screen reader this sentence now, as the outcome of what the person just did (see <see cref="Announce"/>).</summary>
    public void Say(bool refusal) => Announce.Say(text, text.Text, refusal);
}

/// <summary>
/// What Narrator is told when a change is refused or fails, or when a sentence is its outcome: a UI Automation notification event
/// (<c>RaiseNotificationEvent</c>), once per event. A text that merely changes is not an event: typing 99 twice refuses twice, and each refusal
/// is said. Narrator was not run for this; the tests read what was raised.
/// </summary>
internal static class Announce
{
#if TEST_HOOKS
    /// <summary>The sentences raised, in order, for the launch check (nothing can listen to them from outside the process).</summary>
    public static List<string> Log { get; } = [];
#endif

    public static void Say(UIElement source, string message, bool refusal)
    {
#if TEST_HOOKS
        Log.Add(message);
        TestJournal.Write("said " + message);
#endif
        // An error interrupts what is being read; a result waits its turn.
        FrameworkElementAutomationPeer.CreatePeerForElement(source)?.RaiseNotificationEvent(
            refusal ? AutomationNotificationKind.ActionAborted : AutomationNotificationKind.ActionCompleted,
            refusal ? AutomationNotificationProcessing.ImportantMostRecent : AutomationNotificationProcessing.MostRecent,
            message,
            "AgentQueueSettings");
    }
}
