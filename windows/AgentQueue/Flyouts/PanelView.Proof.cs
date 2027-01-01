#if TEST_HOOKS
using AgentQueue.Pages;
using Microsoft.UI.Xaml;
using Microsoft.UI.Xaml.Automation;
using Microsoft.UI.Xaml.Controls;

namespace AgentQueue.Flyouts;

// What the launch check reads of the panel: the controls themselves, never the model behind them.
internal sealed partial class PanelView
{
    /// <summary>How many times the panel drew a status, and how many times its elapsed times ticked; a hidden panel does neither.</summary>
    internal int Renders { get; private set; }

    internal int Ticks { get; private set; }

    /// <summary>Raised when the panel's confirmation has ended, answered or closed with the panel.</summary>
    internal event Action? DialogEnded;

    /// <summary>Raised when the foot shows a sentence (a change's answer or a refusal).</summary>
    internal event Action? Noticed;

    internal IReadOnlyList<PanelRow> Rows => [.. jobs.Items.Cast<PanelRow>()];

    internal string MoreText => more.Visibility == Visibility.Visible ? more.Text : "";

    internal IReadOnlyList<string> CountTexts => [.. counts.Items.Cast<ListViewItem>().Select(AutomationProperties.GetName)];

    internal string StatusWordText => word.Visibility == Visibility.Visible ? word.Text : "";

    internal string ActiveText => active.Visibility == Visibility.Visible ? active.Text : "";

    internal string NotesText => notes.Visibility == Visibility.Visible ? notesText.Text : "";

    internal string StartupText => startup.IsOpen ? startup.Message : "";

    internal Button StartupButton => retry;

    internal string StartupAction => startup.IsOpen && retry.Visibility == Visibility.Visible ? (string)retry.Content : "";

    internal bool RetryShown => startup.IsOpen && retry.Visibility == Visibility.Visible;

    internal string FailureTitle => failure.IsOpen ? failure.Title : "";

    internal bool PausedShown => paused.IsOpen;

    internal bool EmptyShown => empty.Visibility == Visibility.Visible;

    internal string NoticeText => notice.Visibility == Visibility.Visible ? noticeText.Text : "";

    internal string RefusalText => refusal.Visibility == Visibility.Visible ? refusal.Text : "";

    /// <summary>How far the scrolling body can scroll, and how tall its content is: none to scroll while everything fits.</summary>
    internal double ScrollableHeight => scroller.ScrollableHeight;

    internal double ExtentHeight => scroller.ExtentHeight;

    /// <summary>Whether the refusal's whole sentence lies inside what the body shows.</summary>
    internal bool RefusalInsideViewport
    {
        get
        {
            UpdateLayout();
            if (refusal.Visibility != Visibility.Visible) return false;
            var top = refusal.TransformToVisual(scroller).TransformPoint(new Windows.Foundation.Point(0, 0)).Y;
            return top >= -0.5 && top + refusal.ActualHeight <= scroller.ViewportHeight + 0.5;
        }
    }

    internal Button ResumeButton => resume;

    internal bool Asking => asking is not null;

    internal Button StopDrainingButton => stopDraining;

    internal HyperlinkButton NotesLink => notes;

    internal ListView CountsList => counts;

    internal ListView JobsList => jobs;
}
#endif
