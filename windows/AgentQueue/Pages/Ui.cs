using AgentQueue.Core.Contract;
using Microsoft.UI.Xaml;
using Microsoft.UI.Xaml.Automation;
using Microsoft.UI.Xaml.Controls;
using Microsoft.UI.Xaml.Media;

namespace AgentQueue.Pages;

/// <summary>Small builders over the generated token resources, so no page names a color, a space or a radius itself.</summary>
internal static class Ui
{
    public static ResourceDictionary Resources => Application.Current.Resources;

    public static Style Style(string key) => (Style)Resources[key];

    /// <summary>
    /// The font of icon glyphs: WinUI's own symbol font, Segoe Fluent Icons with Segoe MDL2 Assets behind it, so Windows 10 draws
    /// the glyphs too. No page names either font itself (a source check refuses it), and every code point is in both.
    /// </summary>
    public static FontFamily Symbols => (FontFamily)Resources["SymbolThemeFontFamily"];

    public static double Space(int step) => ((Thickness)Resources["AqSpace" + step]).Left;

    public static CornerRadius Radius(string size) => (CornerRadius)Resources["AqRadius" + size];

    /// <summary>The generated style of a Go tone, plain or bold (the status word is bold, as on the Mac).</summary>
    public static Style ToneStyle(Tone tone, bool strong = false) => Style($"AqTone{tone}{(strong ? "Strong" : "")}Text");

    public static TextBlock Text(string text, string? styleKey = null, Style? tone = null)
    {
        var block = new TextBlock { Text = text, TextWrapping = TextWrapping.WrapWholeWords, IsTextSelectionEnabled = false };
        if (styleKey is not null) block.Style = Style(styleKey);
        if (tone is not null) block.Style = tone;
        return block;
    }

    /// <summary>Secondary text in the tone color the contrast gate checks, at the caption size when asked.</summary>
    public static TextBlock Secondary(string text, bool caption = true) =>
        Text(text, tone: Style(caption ? "AqToneNeutralCaptionText" : "AqToneNeutralText"));

    /// <summary>
    /// Gives a button the destructive fill in every state. WinUI styles cannot carry resources, so the generated
    /// dictionary is loaded as the element's own; it follows the theme and the contrast themes.
    /// </summary>
    public static void MakeDestructive(FrameworkElement element) =>
        element.Resources = new ResourceDictionary { Source = new Uri("ms-appx:///Themes/DestructiveButton.xaml") };

    /// <summary>A caption-size tone style, for the status line under a title.</summary>
    public static Style ToneCaptionStyle(Tone tone) => Style($"AqTone{tone}CaptionText");

    /// <summary>A button with an icon glyph (see Symbols) before its label; the label is also its accessible name.</summary>
    public static Button IconButton(string glyph, string label)
    {
        var content = Row(Space(1));
        content.Children.Add(new FontIcon { Glyph = glyph, FontSize = 14 });
        content.Children.Add(new TextBlock { Text = label });
        return Named(new Button { Content = content }, label);
    }

    /// <summary>A small rounded label, in the accent fill when asked; one line that shortens at its end when its row is narrower.</summary>
    public static Border Chip(string text, bool accent = false)
    {
        var label = Text(text, accent ? "AqChipAccentText" : "AqChipText");
        label.TextWrapping = TextWrapping.NoWrap;
        label.MaxLines = 1;
        label.TextTrimming = TextTrimming.CharacterEllipsis;
        return new Border
        {
            Child = label,
            Padding = new Thickness(Space(2), Space(1) / 2, Space(2), Space(1) / 2),
            CornerRadius = Radius("S"),
            Style = Style(accent ? "AqChipAccentStyle" : "AqChipStyle"),
        };
    }

    public static StackPanel Column(double spacing) => new() { Orientation = Orientation.Vertical, Spacing = spacing };

    public static StackPanel Row(double spacing) => new() { Orientation = Orientation.Horizontal, Spacing = spacing };

    /// <summary>
    /// The page's Refresh button: the Mac's name for the command, its keys (Ctrl+R, F5) and the tooltip that names them. A ring turns in it while
    /// <paramref name="run"/> reads; the button stays on, so the keyboard keeps it.
    /// </summary>
    public static Button Refresh(string name, Func<Task> run)
    {
        // The ring keeps its place while it is still, so the button (and what stands beside it) never moves.
        var ring = Named(new ProgressRing { Width = 14, Height = 14, MinWidth = 14, MinHeight = 14, IsActive = false, Opacity = 0 }, "Refreshing");
        // A still ring is nothing to a screen reader, which would otherwise meet a progress bar on every page.
        AutomationProperties.SetAccessibilityView(ring, Microsoft.UI.Xaml.Automation.Peers.AccessibilityView.Raw);
        var content = Row(Space(1));
        content.Children.Add(ring);
        // The button's name says it; the label is not a second element to a screen reader.
        var label = new TextBlock { Text = AgentQueue.Core.Shell.CommandWords.Refresh };
        AutomationProperties.SetAccessibilityView(label, Microsoft.UI.Xaml.Automation.Peers.AccessibilityView.Raw);
        content.Children.Add(label);
        var button = Named(new Button { Content = content }, name);
        var reading = 0;
        Commands.Bind(button, AgentQueue.Core.Shell.AppCommands.Refresh);
        ToolTipService.SetToolTip(button, AgentQueue.Core.Shell.AppCommands.Refresh.Tip);
        AutomationProperties.SetAcceleratorKey(button, AgentQueue.Core.Shell.AppCommands.Refresh.Shortcuts[0].AcceleratorKey);
        button.Click += (_, _) => Fault.Run(async () =>
        {
            Commands.Record(AgentQueue.Core.Shell.AppCommands.Refresh);
            reading++;
            ring.IsActive = true;
            ring.Opacity = 1;
            AutomationProperties.SetAccessibilityView(ring, Microsoft.UI.Xaml.Automation.Peers.AccessibilityView.Control);
            try
            {
                await run();
            }
            finally
            {
                if (--reading == 0)
                {
                    ring.IsActive = false;
                    ring.Opacity = 0;
                    AutomationProperties.SetAccessibilityView(ring, Microsoft.UI.Xaml.Automation.Peers.AccessibilityView.Raw);
                }
            }
        });
        return button;
    }

    public static T Named<T>(T element, string name) where T : DependencyObject
    {
        AutomationProperties.SetName(element, name);
        return element;
    }

    /// <summary>
    /// Names the buttons inside a control's template (<c>CloseButton</c> of an InfoBar, <c>UpSpinButton</c> and <c>DownSpinButton</c> of a
    /// NumberBox), which WinUI names generically ("Close", "Increase"). The parts exist once the control is loaded, so the names are set then.
    /// </summary>
    public static T NameParts<T>(T owner, params (string Part, string Name)[] parts) where T : FrameworkElement
    {
        owner.Loaded += (_, _) => NamePartsNow(owner, parts);
        return owner;
    }

    /// <summary>
    /// Names the parts now. A collapsed control is loaded before it is ever measured, so its template does not exist yet at Loaded:
    /// it is applied here, which runs the control's own naming first so that this one is the last.
    /// </summary>
    public static void NamePartsNow(FrameworkElement owner, params (string Part, string Name)[] parts)
    {
        _ = (owner as Control)?.ApplyTemplate();
        foreach (var (part, name) in parts)
        {
            if (FindPart(owner, part) is { } found) AutomationProperties.SetName(found, name);
        }
    }

    /// <summary>The accessible name of a template part, or null while the control has not been loaded.</summary>
    public static string? PartName(DependencyObject owner, string part) => FindPart(owner, part) is { } found ? AutomationProperties.GetName(found) : null;

    public static FrameworkElement? FindPart(DependencyObject root, string part)
    {
        for (var i = 0; i < Microsoft.UI.Xaml.Media.VisualTreeHelper.GetChildrenCount(root); i++)
        {
            var child = Microsoft.UI.Xaml.Media.VisualTreeHelper.GetChild(root, i);
            if (child is FrameworkElement { } element && element.Name == part) return element;
            if (FindPart(child, part) is { } found) return found;
        }
        return null;
    }
}
