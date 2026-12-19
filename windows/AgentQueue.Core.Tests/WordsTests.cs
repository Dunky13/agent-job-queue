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
    public void BytesAreGibibytes(double bytes, string expected) => Assert.Equal(expected, Words.Gibibytes(bytes));
}
