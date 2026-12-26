using System.Globalization;
using System.Text.Json;
using AgentQueue.Core.Shell;

namespace AgentQueue.Core.Tests;

public class WordsTests
{
    [Fact]
    public void DurationsMatchTheMacsFixture()
    {
        using var copy = JsonDocument.Parse(Repository.Fixture("ui-copy.json"));
        var cases = copy.RootElement.GetProperty("durations").EnumerateArray().ToList();
        Assert.NotEmpty(cases);
        foreach (var item in cases) Assert.Equal(item[1].GetString(), Words.Duration(item[0].GetDouble()));
    }

    [Fact]
    public void TheFoldLineMatchesTheMacsFixture()
    {
        using var copy = JsonDocument.Parse(Repository.Fixture("ui-copy.json"));
        foreach (var item in copy.RootElement.GetProperty("moreWaiting").EnumerateArray()) Assert.Equal(item[1].GetString(), Words.MoreWaiting(item[0].GetInt32()));
    }

    [Theory]
    [InlineData(1_073_741_824, "1 GiB")]
    [InlineData(1_610_612_736, "1.5 GiB")]
    [InlineData(2_147_483_648, "2 GiB")]
    [InlineData(4_294_967_296, "4 GiB")]
    public void BytesAreGibibytes(double bytes, string expected) => Assert.Equal(expected, Words.Gibibytes(bytes, CultureInfo.InvariantCulture));

    [Fact]
    public void FinishedTimesKeepTheirTimeInEveryCulture()
    {
        var finished = new DateTimeOffset(2026, 12, 18, 16, 33, 0, TimeSpan.Zero);
        var today = finished.ToLocalTime().DateTime.AddDays(2);
        foreach (var name in new[] { "en-US", "nl-NL", "sv-SE" })
        {
            var culture = CultureInfo.GetCultureInfo(name);
            var text = Words.FinishedAt(finished, today, culture);
            Assert.EndsWith(" at " + finished.ToLocalTime().ToString("t", culture), text, StringComparison.Ordinal);
            Assert.StartsWith("finished ", text, StringComparison.Ordinal);
            Assert.Contains(CultureInfo.InvariantCulture.DateTimeFormat.GetAbbreviatedMonthName(finished.ToLocalTime().Month), text, StringComparison.Ordinal);
            Assert.Contains("2026", text, StringComparison.Ordinal);
            Assert.DoesNotMatch(@" at \p{L}$", text); // never a bare AM/PM letter standing in for the time
        }
        Assert.Equal("finished " + finished.ToLocalTime().ToString("t", CultureInfo.GetCultureInfo("en-US")),
            Words.FinishedAt(finished, finished.ToLocalTime().DateTime, CultureInfo.GetCultureInfo("en-US")));
    }
}

public class ContrastTests
{
    [Fact]
    public void RatiosAreWcagsAndCompositingIsStraightAlpha()
    {
        var (black, white) = (new Rgba(0, 0, 0), new Rgba(255, 255, 255));
        Assert.Equal(21, Contrast.Ratio(black, white), 6);
        Assert.Equal(1, Contrast.Ratio(white, white), 6);
        // The same pair either way round.
        Assert.Equal(Contrast.Ratio(black, white), Contrast.Ratio(white, black), 9);
        // #767676 on white is the textbook 4.54:1.
        Assert.Equal(4.54, Contrast.Ratio(new Rgba(0x76, 0x76, 0x76), white), 2);
        // Half black over white is mid-gray; a transparent color shows what is below it.
        Assert.Equal(new Rgba(127.5, 127.5, 127.5), new Rgba(0, 0, 0, 0.5).Over(white));
        Assert.Equal(white, new Rgba(0, 0, 0, 0).Over(white));
    }
}
