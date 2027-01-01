using System.Text.Json;
using AgentQueue.Core.Updates;

namespace AgentQueue.Core.Tests.Updates;

public sealed class UpdateWordsTests
{
    [Fact]
    public void TheSharedWordsAreTheMacsFromTheSharedCopy()
    {
        using var document = JsonDocument.Parse(Repository.Fixture("ui-copy.json"));
        var about = document.RootElement.GetProperty("aboutPage");
        string Word(string key) => about.GetProperty(key).GetString()!;
        Assert.Equal(
            [Word("title"), Word("version"), Word("unknownVersion"), Word("untrackedBuild"), Word("build"), Word("untrackedSuffix"), Word("updates"), Word("untrackedReason"), Word("releases"), Word("check"), Word("available"), Word("noBuildNumber")],
            [UpdateWords.About, UpdateWords.Version, UpdateWords.UnknownVersion, UpdateWords.UntrackedBuild, UpdateWords.Build, UpdateWords.UntrackedSuffix, UpdateWords.Updates, UpdateWords.UntrackedReason, UpdateWords.Releases, UpdateWords.Check, UpdateWords.Available, UpdateWords.NoBuildNumber]);
    }

    [Fact]
    public void TheSentencesOfTheMacsUpdaterAreTheMacsFromItsSource()
    {
        var swift = File.ReadAllText(Path.Combine(Repository.Root, "native", "Updates", "AgentUpdates.swift"));
        foreach (var sentence in new[] { UpdateWords.TestBuild, UpdateWords.Intro, UpdateWords.IncompleteInstallation, UpdateWords.WaitingRefused, UpdateWords.WaitingFailed })
            Assert.Contains("\"" + sentence + "\"", swift, StringComparison.Ordinal);
        Assert.Contains("\"Install Update \\(", swift, StringComparison.Ordinal);
        Assert.Equal("Install Update {}…", UpdateWords.InstallTitle);
    }

    [Theory]
    [InlineData("0.1.0", 6, true, "0.1.0 · build 6")]
    [InlineData("0.1.0", 6, false, "0.1.0 · build 6 (untracked)")]
    [InlineData("0.1.0", 0, false, "0.1.0 · untracked build")]
    [InlineData(null, 6, true, "Unknown version · build 6")]
    [InlineData("", 0, false, "Unknown version · untracked build")]
    public void TheVersionIsShownAsTheMacShowsIt(string? version, int build, bool published, string expected) =>
        Assert.Equal(expected, UpdateWords.VersionLine(version, build, published));

    [Fact]
    public void ANewBuildIsNamedByVersionAndBuildBecauseOneVersionHasManyBuilds()
    {
        var offer = new UpdateOffer("0.2.0", 7, "", "", "", 1, "");
        Assert.Equal("0.2.0 · build 7", UpdateWords.OfferName(offer));
        Assert.Equal("Install Update 0.2.0 · build 7…", UpdateWords.InstallLabel(offer));
    }

    [Fact]
    public void NoSentenceNamesTheMacOrAFixedIconFont()
    {
        foreach (var field in typeof(UpdateWords).GetFields().Where(f => f.FieldType == typeof(string) && f.IsLiteral).Select(f => (string)f.GetRawConstantValue()!))
        {
            Assert.DoesNotContain("macOS", field, StringComparison.Ordinal);
            Assert.DoesNotContain("package manager", field, StringComparison.Ordinal);
            Assert.DoesNotContain("\u2014", field, StringComparison.Ordinal);
        }
    }

    [Fact]
    public void TheSettingsFileKeepsWhatItHoldsAndAnythingElseMeansChecksOff()
    {
        var directory = Path.Combine(Path.GetTempPath(), "agent-queue-store-" + Guid.NewGuid().ToString("N"));
        try
        {
            var path = Path.Combine(directory, "updates.json");
            var store = new FileUpdateStore(path);
            Assert.Equal(UpdateSettings.Default, store.Load());
            var kept = new UpdateSettings(true, new DateTimeOffset(2026, 12, 31, 10, 0, 0, TimeSpan.Zero), 7, 8, "0.2.0");
            store.Save(kept);
            Assert.Equal(kept, store.Load());
            Assert.Equal([path], Directory.GetFiles(directory));
            foreach (var body in new[] { "", "not json", "{}", "{\"automatic\":true}", "{\"automatic\":true,\"notifiedBuild\":-1,\"pendingBuild\":0}", "{\"automatic\":true,\"notifiedBuild\":0,\"pendingBuild\":0,\"extra\":1}",
                "{\"automatic\":\"yes\",\"notifiedBuild\":0,\"pendingBuild\":0}", "{\"automatic\":true,\"automatic\":true,\"notifiedBuild\":0,\"pendingBuild\":0}", "{\"automatic\":true,\"notifiedBuild\":0,\"pendingBuild\":0,\"lastChecked\":\"yesterday\"}",
                "{\"automatic\":true,\"notifiedBuild\":0,\"pendingBuild\":1,\"pendingVersion\":\"<b>\"}", new string(' ', 5000) + "{\"automatic\":true,\"notifiedBuild\":0,\"pendingBuild\":0}" })
            {
                File.WriteAllText(path, body);
                Assert.Equal(UpdateSettings.Default, store.Load());
            }
        }
        finally
        {
            if (Directory.Exists(directory)) Directory.Delete(directory, recursive: true);
        }
    }
}
