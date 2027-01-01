using Microsoft.UI.Xaml;
using Microsoft.UI.Xaml.Automation;
using Microsoft.UI.Xaml.Automation.Peers;
using Microsoft.UI.Xaml.Controls;

namespace AgentQueue.Pages;

/// <summary>What the Queue's and Learning's rows share (the Mac's <c>ClickableRow</c>): the card, its outline while open, its look under the pointer and the chevron.</summary>
internal static class RowCard
{
    public static Style Style(bool selected, bool pointer) => Ui.Style((selected, pointer) switch
    {
        (true, true) => "AqRowCardSelectedPointerStyle",
        (true, false) => "AqRowCardSelectedStyle",
        (false, true) => "AqRowCardPointerStyle",
        _ => "AqRowCardStyle",
    });

    /// <summary>Says when the pointer is over the row. A row that moves is taken out and put back, and gets no PointerExited on the way.</summary>
    public static void Watch(UIElement row, Action<bool> over)
    {
        row.PointerEntered += (_, _) => over(true);
        row.PointerExited += (_, _) => over(false);
        row.PointerCanceled += (_, _) => over(false);
        if (row is FrameworkElement element) element.Unloaded += (_, _) => over(false);
    }

    /// <summary>A row opens: the chevron at its end says so, for the eye only.</summary>
    public static FontIcon Chevron()
    {
        var chevron = new FontIcon { Glyph = "\uE76C", FontSize = 12, VerticalAlignment = VerticalAlignment.Center };
        AutomationProperties.SetAccessibilityView(chevron, AccessibilityView.Raw);
        return chevron;
    }
}
