#if TEST_HOOKS
using AgentQueue.Core.Shell;
using Microsoft.UI.Xaml;
using Microsoft.UI.Xaml.Automation;
using Microsoft.UI.Xaml.Controls;
using Microsoft.UI.Xaml.Input;
using Microsoft.UI.Xaml.Media;

namespace AgentQueue.Pages;

/// <summary>What the launch check reads back from a page's proof: each named check and what the page showed for it, and the failure that stopped it.</summary>
internal sealed record PageProof(Dictionary<string, bool> Checks, Dictionary<string, string> Seen, string? Error);

/// <summary>The few things every page proof does the same way.</summary>
internal static class ProofKit
{
    /// <summary>Waits for something the page does on its own, and names the step when it never happens.</summary>
    public static async Task Bounded(Task task, string step)
    {
        try
        {
            await task.WaitAsync(TimeSpan.FromSeconds(10));
        }
        catch (TimeoutException)
        {
            throw new TimeoutException($"the proof gave up waiting for: {step}");
        }
    }

    public static string Describe(object? element) => element switch
    {
        null => "nothing",
        Button button => "button " + AutomationProperties.GetName(button),
        HyperlinkButton link => "link " + AutomationProperties.GetName(link),
        ComboBox combo => "combo " + AutomationProperties.GetName(combo),
        ToggleSwitch toggle => "switch " + AutomationProperties.GetName(toggle),
        PasswordBox box => "password " + AutomationProperties.GetName(box),
        // A number box is its text box and its two spin buttons to the keyboard; it is one stop, named for the box.
        TextBox text when Ancestor<NumberBox>(text) is { } number => "number " + AutomationProperties.GetName(number),
        NumberBox number => "number " + AutomationProperties.GetName(number),
        TextBlock text => "text " + text.Text[..Math.Min(24, text.Text.Length)],
        FrameworkElement other => other.GetType().Name,
        _ => element.GetType().Name,
    };

    public static T? Ancestor<T>(DependencyObject element) where T : class
    {
        for (var parent = VisualTreeHelper.GetParent(element); parent is not null; parent = VisualTreeHelper.GetParent(parent))
        {
            if (parent is T found) return found;
        }
        return null;
    }

    public static bool IsInside(DependencyObject element, DependencyObject page)
    {
        for (var parent = element; parent is not null; parent = VisualTreeHelper.GetParent(parent))
        {
            if (ReferenceEquals(parent, page)) return true;
        }
        return false;
    }

    /// <summary>The keyboard walk from <paramref name="start"/>: what Tab reaches, in order, and no further than the page.</summary>
    public static List<string> TabOrder(FrameworkElement page, Control start)
    {
        _ = start.Focus(FocusState.Keyboard);
        var order = new List<string> { Describe(FocusManager.GetFocusedElement(page.XamlRoot)) };
        // The overloads without options need a CoreWindow, which WinUI desktop has none of: the search is scoped to this window's content.
        var scope = new FindNextElementOptions { SearchRoot = page.XamlRoot.Content };
        for (var i = 0; i < 24 && FocusManager.FindNextElement(FocusNavigationDirection.Next, scope) is UIElement next && IsInside(next, page); i++)
        {
            _ = next.Focus(FocusState.Keyboard);
            var said = Describe(next);
            if (said != order[^1]) order.Add(said);
        }
        return order;
    }

    /// <summary>Every sentence the page shows, from the visual tree: what a person reads.</summary>
    public static List<string> AllText(DependencyObject root)
    {
        var found = new List<string>();
        void Walk(DependencyObject node)
        {
            // What a collapsed part holds is not on screen, whatever its own visibility says.
            if (node is UIElement { Visibility: Visibility.Collapsed }) return;
            if (node is TextBlock { Text.Length: > 0 } text && text.Visibility == Visibility.Visible) found.Add(text.Text);
            for (var i = 0; i < VisualTreeHelper.GetChildrenCount(node); i++) Walk(VisualTreeHelper.GetChild(node, i));
        }
        Walk(root);
        return found;
    }

    /// <summary>The brush a theme dictionary ("Light", "Dark") defines under a key, searched through the merged dictionaries: what the page would draw in that theme.</summary>
    public static SolidColorBrush? ThemeBrush(ResourceDictionary dictionary, string theme, string key)
    {
        if (dictionary.ThemeDictionaries.TryGetValue(theme, out var found) && found is ResourceDictionary themed && themed.TryGetValue(key, out var brush) && brush is SolidColorBrush solid) return solid;
        foreach (var merged in dictionary.MergedDictionaries)
        {
            if (ThemeBrush(merged, theme, key) is { } inner) return inner;
        }
        return null;
    }

    /// <summary>A brush as the theme gives it, laid over what is under it, for the contrast checks.</summary>
    public static Rgba Resolve(Brush? brush, Rgba under) =>
        brush is SolidColorBrush solid
            ? new Rgba(solid.Color.R, solid.Color.G, solid.Color.B, solid.Color.A / 255.0 * solid.Opacity).Over(under)
            : throw new InvalidOperationException($"A part is painted with {brush?.GetType().Name ?? "nothing"}, which the contrast proof cannot resolve.");
}
#endif
