using System.Text.RegularExpressions;
using System.Xml.Linq;
using AgentQueue.Core.Contract;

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
        foreach (var file in new[] { "Tokens.xaml" })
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

    // Colors come from the tokens or the platform's own brushes (spec section 1), never a value typed into a style: a literal that looks fine in
    // one theme is invisible in another, which is what the first Linux meter did.
    [Fact]
    public void TheHandWrittenStylesTypeNoColor()
    {
        var text = File.ReadAllText(Path.Combine(Repository.Root, "windows", "AgentQueue", "Themes", "Controls.xaml"));
        Assert.DoesNotMatch("#[0-9A-Fa-f]{3,8}\\b", text);
        Assert.DoesNotContain("<SolidColorBrush", text, StringComparison.Ordinal);
    }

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
