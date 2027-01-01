using Microsoft.UI.Xaml;
using Microsoft.UI.Xaml.Controls;
using Microsoft.UI.Xaml.Input;
using Microsoft.UI.Xaml.Media;

namespace AgentQueue.Pages;

/// <summary>
/// What every page does when it takes the keyboard's control away: a button that is about to be turned off or hidden hands the keyboard on first, because WinUI would
/// otherwise drop it or pick the next tab stop (which can be another row). The Queue's rows did this alone; the pages share it now.
/// </summary>
internal static class FocusHandoff
{
    /// <summary>The element that holds the keyboard, or null.</summary>
    public static object? Held(XamlRoot? root) => root is null ? null : FocusManager.GetFocusedElement(root);

    /// <summary>Whether <paramref name="element"/> is <paramref name="host"/> or inside it.</summary>
    public static bool IsInside(object? element, DependencyObject host)
    {
        for (var node = element as DependencyObject; node is not null; node = VisualTreeHelper.GetParent(node))
        {
            if (ReferenceEquals(node, host)) return true;
        }
        return false;
    }

    /// <summary>When the control holds the keyboard and is about to stop being usable, gives the keyboard to <paramref name="to"/> now. True when it did.</summary>
    public static bool Hand(object? held, Control control, bool staysUsable, Func<Control?> to)
    {
        if (staysUsable || !ReferenceEquals(held, control)) return false;
        return to() is { } next && next.Focus(FocusState.Programmatic);
    }
}
