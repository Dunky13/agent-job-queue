using AgentQueue.Core.Contract;
using Microsoft.UI.Xaml;
using Microsoft.UI.Xaml.Automation;
using Microsoft.UI.Xaml.Controls;

namespace AgentQueue.Pages;

/// <summary>Small builders over the generated token resources, so no page names a color, a space or a radius itself.</summary>
internal static class Ui
{
    public static ResourceDictionary Resources => Application.Current.Resources;

    public static Style Style(string key) => (Style)Resources[key];

    public static double Space(int step) => ((Thickness)Resources["AqSpace" + step]).Left;

    public static CornerRadius Radius(string size) => (CornerRadius)Resources["AqRadius" + size];

    /// <summary>The generated style of a Go tone. An unknown tone is a contract violation, shown, not guessed.</summary>
    public static Style ToneStyle(string tone) => tone switch
    {
        Tone.Neutral => Style("AqToneNeutralText"),
        Tone.Positive => Style("AqTonePositiveText"),
        Tone.Caution => Style("AqToneCautionText"),
        Tone.Critical => Style("AqToneCriticalText"),
        _ => throw new ContractException($"The queue sent the tone \"{tone}\", which the contract does not define."),
    };

    public static TextBlock Text(string text, string? styleKey = null, Style? tone = null)
    {
        var block = new TextBlock { Text = text, TextWrapping = TextWrapping.WrapWholeWords, IsTextSelectionEnabled = false };
        if (styleKey is not null) block.Style = Style(styleKey);
        if (tone is not null) block.Style = tone;
        return block;
    }

    /// <summary>Secondary text in the tone color the contrast gate checks; a caption is 12 px.</summary>
    public static TextBlock Secondary(string text, bool caption = true)
    {
        var block = Text(text, tone: Style("AqToneNeutralText"));
        if (caption) block.FontSize = 12;
        return block;
    }

    public static StackPanel Column(double spacing) => new() { Orientation = Orientation.Vertical, Spacing = spacing };

    public static StackPanel Row(double spacing) => new() { Orientation = Orientation.Horizontal, Spacing = spacing };

    public static T Named<T>(T element, string name) where T : DependencyObject
    {
        AutomationProperties.SetName(element, name);
        return element;
    }
}
