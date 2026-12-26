using System.Text.RegularExpressions;
using System.Xml.Linq;
using AgentQueue.Core.Contract;
using AgentQueue.Core.Shell;

namespace AgentQueue.Core.Tests;

/// <summary>
/// The app's pages look styles and brushes up by name at run time, and a name that is missing fails only when its page is built, or in a theme
/// nobody ran. These read the resource files and the pages' source, so a missing key or a theme that lacks one is a test failure.
/// </summary>
public partial class ThemeResourceTests
{
    private static readonly XNamespace X = "http://schemas.microsoft.com/winfx/2006/xaml";

    private static XDocument Themes(string file) => XDocument.Load(Path.Combine(Repository.Root, "windows", "AgentQueue", "Themes", file));

    private static IEnumerable<string> Keys(XContainer scope) => scope.Descendants().Select(e => (string?)e.Attribute(X + "Key")).OfType<string>();

    [Fact]
    public void EveryThemeDictionaryDefinesTheSameKeys()
    {
        foreach (var file in new[] { "Tokens.xaml", "Controls.xaml" })
        {
            var themes = Themes(file).Descendants().Where(e => e.Name.LocalName == "ResourceDictionary" && (string?)e.Attribute(X + "Key") is "Light" or "Dark" or "HighContrast")
                .ToDictionary(e => (string)e.Attribute(X + "Key")!, e => e);
            Assert.Equal(["Dark", "HighContrast", "Light"], themes.Keys.Order(StringComparer.Ordinal));
            var light = Keys(themes["Light"]).Order(StringComparer.Ordinal).ToList();
            Assert.NotEmpty(light);
            foreach (var theme in new[] { "Dark", "HighContrast" })
                Assert.Equal(light, Keys(themes[theme]).Order(StringComparer.Ordinal).ToList());
        }
    }

    // Colors come from the tokens or the platform's own resources (spec section 1), never a value typed into a style: a literal that looks fine in
    // one theme is invisible in another, which is what the first Linux meter did. A color-bearing attribute of a hand-written dictionary must be a
    // markup extension (a resource lookup), which rules out hex values, named colors ("Gray", "Transparent") and <Color> elements alike; and the
    // pages' C# paints with resources, not with colors made in code.
    [Fact]
    public void TheHandWrittenStylesTypeNoColor()
    {
        var document = Themes("Controls.xaml");
        Assert.DoesNotContain(document.Descendants(), e => e.Name.LocalName == "Color");
        string[] brushProperties = ["Background", "BorderBrush", "Foreground", "Fill", "Stroke", "Color"];
        var typed = new List<string>();
        foreach (var element in document.Descendants())
        {
            foreach (var attribute in element.Attributes().Where(a => brushProperties.Contains(a.Name.LocalName, StringComparer.Ordinal)))
                if (!attribute.Value.StartsWith('{')) typed.Add($"{element.Name.LocalName} {attribute.Name.LocalName}=\"{attribute.Value}\"");
            if (element.Name.LocalName == "Setter" && brushProperties.Contains((string?)element.Attribute("Property") ?? "", StringComparer.Ordinal) && !((string?)element.Attribute("Value") ?? "").StartsWith('{'))
                typed.Add($"Setter {(string?)element.Attribute("Property")}=\"{(string?)element.Attribute("Value")}\"");
        }
        Assert.Empty(typed);
        Assert.DoesNotMatch("#[0-9A-Fa-f]{3,8}\\b", File.ReadAllText(Path.Combine(Repository.Root, "windows", "AgentQueue", "Themes", "Controls.xaml")));

        var inCode = Directory.EnumerateFiles(Path.Combine(Repository.Root, "windows", "AgentQueue"), "*.cs", SearchOption.AllDirectories)
            .Where(path => !path.Contains($"{Path.DirectorySeparatorChar}obj{Path.DirectorySeparatorChar}", StringComparison.Ordinal))
            .SelectMany(path => ColorInCode().Matches(File.ReadAllText(path)).Select(match => $"{Path.GetFileName(path)}: {match.Value}"))
            .ToList();
        Assert.Empty(inCode);
    }

    // The meter's contrast-theme mapping is the app's own (the platform maps the accent fill to the window color), so it is held to the system
    // colors here against the two classic contrast palettes: each part needs 3:1 against the window it is drawn on (the track is the window), and
    // the mark's fill against the share it sits on or its edge against the window. The queue's share against other apps' share is told by the gap.
    [Fact]
    public void TheMetersContrastThemeColorsContrastInTheClassicPalettes()
    {
        var themes = Themes("Controls.xaml").Descendants().Single(e => e.Name.LocalName == "ResourceDictionary" && (string?)e.Attribute(X + "Key") == "HighContrast");
        string Mapped(string key) => Regex.Match((string)themes.Elements().Single(e => (string?)e.Attribute(X + "Key") == key).Attribute("Color")!, @"\{ThemeResource SystemColor(\w+)Color\}").Groups[1].Value;
        var map = MeterParts.ToDictionary(part => part, part => Mapped($"AqMeter{part}Brush"));
        Assert.Equal(["Highlight", "WindowText", "Window", "WindowText", "HighlightText", "WindowText"], map.Values.ToArray());
        // Windows' classic High Contrast Black and High Contrast White. The four Windows 11 contrast themes (Aquatic, Desert, Dusk, Night sky) are not
        // here: Microsoft's Learn page "Contrast themes" shows their colors only as images, with no values, and users can edit them, so values recalled
        // from memory would be presented as fact. What it does document is followed instead: SystemColor resources only, each foreground paired with its
        // background (WindowText on Window, HighlightText on Highlight), and no hard-coded color in a HighContrast dictionary.
        var palettes = new[]
        {
            new Dictionary<string, Rgba> { ["Window"] = new(0, 0, 0), ["WindowText"] = new(255, 255, 255), ["Highlight"] = new(0x1A, 0xEB, 0xFF), ["HighlightText"] = new(0, 0, 0) },
            new Dictionary<string, Rgba> { ["Window"] = new(255, 255, 255), ["WindowText"] = new(0, 0, 0), ["Highlight"] = new(0x37, 0x00, 0x6E), ["HighlightText"] = new(255, 255, 255) },
        };
        foreach (var palette in palettes)
        {
            Rgba Of(string part) => palette[map[part]];
            var window = palette["Window"];
            foreach (var part in new[] { "Queue", "Other", "Outline" }) Assert.True(Contrast.Ratio(Of(part), window) >= 3, $"{part} on the window");
            Assert.True(Contrast.Ratio(Of("MarkOutline"), window) >= 3, "the mark's edge on the window");
            Assert.True(Contrast.Ratio(Of("Mark"), Of("Queue")) >= 3, "the mark on the queue's share");
            Assert.True(Contrast.Ratio(Of("Mark"), Of("Other")) >= 3, "the mark on other apps' share");
        }
    }

    private static readonly string[] MeterParts = ["Queue", "Other", "Track", "Outline", "Mark", "MarkOutline"];

    // A color made in code: the helpers and constructors, and a declaration of the Color type itself (which a target-typed "new()" would hide).
    [GeneratedRegex(@"\bColors\.|ColorHelper\.|Color\.From|new SolidColorBrush\(|new Color\b|Windows\.UI\.Color\b|(?<![.\w])Color\??\s+\w+\s*(=|;|,|\))|<Color>|\bColor\[\]")]
    private static partial Regex ColorInCode();

    [Fact]
    public void EveryResourceTheAppsPagesNameIsDefined()
    {
        var defined = new HashSet<string>(Keys(Themes("Tokens.xaml")).Concat(Keys(Themes("Controls.xaml"))), StringComparer.Ordinal);
        // The names built from a tone, a size or a step: each value the code can ask for.
        foreach (var tone in Enum.GetNames<Tone>())
        {
            foreach (var key in new[] { $"AqTone{tone}Text", $"AqTone{tone}StrongText", $"AqTone{tone}CaptionText", $"AqMeterFill{tone}Style" }) Assert.Contains(key, defined);
        }
        foreach (var key in new[] { "AqMeterFillAccentStyle", "AqSpace1", "AqSpace2", "AqSpace3", "AqSpace4", "AqSpace5", "AqRadiusS", "AqRadiusM" }) Assert.Contains(key, defined);
        var source = Directory.EnumerateFiles(Path.Combine(Repository.Root, "windows", "AgentQueue"), "*.cs", SearchOption.AllDirectories)
            .Where(path => !path.Contains($"{Path.DirectorySeparatorChar}obj{Path.DirectorySeparatorChar}", StringComparison.Ordinal))
            .SelectMany(path => ResourceName().Matches(File.ReadAllText(path)).Select(match => (Path.GetFileName(path), match.Groups[1].Value)))
            .ToList();
        Assert.NotEmpty(source);
        // The three prefixes the code completes with a step, a size or a tone (each completion is asked for above).
        var prefixes = new[] { "AqSpace", "AqRadius", "AqMeterFill" };
        var missing = source.Where(entry => !defined.Contains(entry.Item2) && !prefixes.Contains(entry.Item2)).Select(entry => $"{entry.Item1}: {entry.Item2}").Distinct().ToList();
        Assert.Empty(missing);
    }

    // A string that is a whole resource name of the app: "Aq", then letters and digits, with no interpolation hole.
    [GeneratedRegex("\"(Aq[A-Za-z0-9]+)\"")]
    private static partial Regex ResourceName();
}
