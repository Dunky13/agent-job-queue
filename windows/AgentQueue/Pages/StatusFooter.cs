using System.Globalization;
using AgentQueue.Status;
using Microsoft.UI.Xaml;
using Microsoft.UI.Xaml.Automation;
using Microsoft.UI.Xaml.Controls;
using Microsoft.UI.Xaml.Shapes;

namespace AgentQueue.Pages;

/// <summary>
/// The line at the foot of a page: the last change (or what is happening now) with a dot in the Mac's two colors, normal and a connection
/// problem (<c>QueueFooter</c> on the Mac). The Queue and System pages share it, so both say the same thing about the same reading.
/// </summary>
internal sealed class StatusFooter : StackPanel
{
    private readonly TextBlock text = Ui.Secondary("Connecting…");
    private readonly Ellipse dot = new() { Width = 6, Height = 6, VerticalAlignment = VerticalAlignment.Center };
    // A change's sentence has the Mac's checkmark in the dot's place.
    private readonly TextBlock check = new() { Text = "\uE73E", FontFamily = new Microsoft.UI.Xaml.Media.FontFamily("Segoe Fluent Icons"), FontSize = 12, VerticalAlignment = VerticalAlignment.Center, Visibility = Visibility.Collapsed };

    public StatusFooter()
    {
        Orientation = Orientation.Horizontal;
        Spacing = Ui.Space(2);
        Padding = new Thickness(Ui.Space(5), Ui.Space(2), Ui.Space(5), Ui.Space(2));
        AutomationProperties.SetAccessibilityView(check, Microsoft.UI.Xaml.Automation.Peers.AccessibilityView.Raw);
        Children.Add(dot);
        Children.Add(check);
        Children.Add(text);
    }

    public string Text => text.Text;

    /// <summary>
    /// Shows the footer for the monitor's last reading; <paramref name="busy"/> is the page's own change in flight ("Updating queue…") and
    /// <paramref name="notice"/> the sentence of the last change, which takes the line's place while it is shown.
    /// </summary>
    public void Show(QueueMonitor monitor, bool busy, string? notice = null)
    {
        dot.Style = Ui.Style(monitor.Error is null ? "AqFooterDotStyle" : "AqFooterDotProblemStyle");
        dot.Visibility = notice is null ? Visibility.Visible : Visibility.Collapsed;
        check.Visibility = notice is null ? Visibility.Collapsed : Visibility.Visible;
        text.Text = notice ?? (busy ? "Updating queue…"
            : monitor.LastRefreshed is { } at ? $"Last change {at.ToLocalTime().ToString("t", CultureInfo.CurrentCulture)}"
            : "Connecting…");
    }
}
