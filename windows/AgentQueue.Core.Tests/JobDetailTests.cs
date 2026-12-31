using System.Globalization;
using AgentQueue.Core.Cli;
using AgentQueue.Core.Contract;
using AgentQueue.Core.Shell;

namespace AgentQueue.Core.Tests;

public class JobDetailTests
{
    private static readonly CultureInfo English = CultureInfo.GetCultureInfo("en-US");
    private static string Month(DateTimeOffset moment) => CultureInfo.InvariantCulture.DateTimeFormat.GetAbbreviatedMonthName(moment.Month);

    // English copy: the month is the English abbreviation whatever the user's language; the order and the clock are the locale's.
    [Theory]
    [InlineData("en-US", "Dec 20, 2026")]
    [InlineData("en-GB", "20 Dec 2026")]
    [InlineData("nl-NL", "20 Dec 2026")]
    [InlineData("sv-SE", "20 Dec 2026")]
    [InlineData("en-CA", "20 Dec 2026")]
    [InlineData("de-DE", "20 Dec 2026")]
    public void TheDateIsEnglishInTheLocalesOrderWithTheLocalesClock(string name, string date)
    {
        var culture = CultureInfo.GetCultureInfo(name);
        var moment = new DateTimeOffset(2026, 12, 20, 15, 4, 5, TimeSpan.Zero);
        var local = moment.ToLocalTime();
        // The local day can differ from the 20th in a far zone: compare what was formatted with the same local date.
        var expected = date.StartsWith("Dec", StringComparison.Ordinal) ? $"{Month(local)} {local.Day}, {local.Year}" : $"{local.Day} {Month(local)} {local.Year}";
        Assert.Equal($"{expected} at {local.ToString("T", culture)}", Words.Timestamp(moment.ToString("O", CultureInfo.InvariantCulture), culture));
        Assert.DoesNotMatch(@"dec\.|déc|dez", Words.Timestamp(moment.ToString("O", CultureInfo.InvariantCulture), culture));
    }

    // The clock is the culture's: 12 hours with an AM/PM marker for en-US and en-CA, 24 hours without one for the others.
    [Theory]
    [InlineData("en-US", true)]
    [InlineData("en-CA", true)]
    [InlineData("en-GB", false)]
    [InlineData("nl-NL", false)]
    [InlineData("de-DE", false)]
    [InlineData("sv-SE", false)]
    public void TheClockIsTheLocalesOwn(string name, bool twelveHours)
    {
        var text = Words.Timestamp("2026-12-20T15:04:05Z", CultureInfo.GetCultureInfo(name), TimeZoneInfo.Utc);
        var time = text[(text.IndexOf(" at ", StringComparison.Ordinal) + 4)..];
        if (twelveHours) Assert.Matches(@"^\d{1,2}:04:05\s?[AaPp]\.?\s?[Mm]\.?$", time);
        else Assert.Matches(@"^\d{1,2}:04:05$", time);
    }

    // September is "Sep" on every platform (the Mac's ICU writes "Sep" for these regions).
    [Theory]
    [InlineData("en-US", "Sep 15, 2026")]
    [InlineData("en-GB", "15 Sep 2026")]
    [InlineData("nl-NL", "15 Sep 2026")]
    public void SeptemberIsSep(string name, string date) =>
        Assert.StartsWith(date, Words.Timestamp("2026-09-15T12:00:00Z", CultureInfo.GetCultureInfo(name), TimeZoneInfo.Utc), StringComparison.Ordinal);

    // The order comes from the date tokens only: literals, escapes and the weekday do not count, and an ISO pattern is year first.
    [Theory]
    [InlineData("ddd, MMM d yyyy", "Sep 15, 2026")]
    [InlineData("'day' MM/dd/yyyy", "Sep 15, 2026")]
    [InlineData("\\d MM/dd/yyyy", "Sep 15, 2026")]
    [InlineData("yyyy-MM-dd", "15 Sep 2026")]
    [InlineData("M/d/yyyy", "Sep 15, 2026")]
    [InlineData("'d\\'d' MM/dd/yyyy", "Sep 15, 2026")]
    [InlineData("d'x'dd/MM/yyyy", "15 Sep 2026")]
    public void TheOrderReadsOnlyTheDateTokens(string pattern, string date)
    {
        var culture = (CultureInfo)CultureInfo.GetCultureInfo("en-US").Clone();
        culture.DateTimeFormat.ShortDatePattern = pattern;
        Assert.StartsWith(date, Words.Timestamp("2026-09-15T12:00:00Z", culture, TimeZoneInfo.Utc), StringComparison.Ordinal);
    }

    private static Snapshot Queue() => StrictJson.Parse<Snapshot>(Repository.Fixture("queue.json"), "status");
    private static Job Job(int id) => Queue().Jobs.Single(j => j.Id == id);

    [Fact]
    public void ARunningJobWithResourcesSaysWhatTheMacSays()
    {
        var rows = JobDetailText.Rows(Job(1), English);
        Assert.Equal(["Project", "Branch", "Directory", "Executable", "Command", "Submitted", "Started", "Prediction", "Expected duration", "Measured usage", "CPU cost"], rows.Select(r => r.Label).ToArray());
        string Value(string label) => rows.Single(r => r.Label == label).Value;
        Assert.Equal("python3 validate.py --suite 'all checks'", Value("Command"));
        Assert.Equal("Estimate 2 GiB · 2 CPU cores · low confidence (3 runs, family)", Value("Prediction"));
        Assert.Equal("1m", Value("Expected duration"));
        Assert.Equal("Memory 1 GiB · peak 1.5 GiB · 1.5 CPU cores · partial sample coverage", Value("Measured usage"));
        Assert.Equal("20.0 CPU-seconds over 15s (5 samples)", Value("CPU cost"));
    }

    [Fact]
    public void AWaitingJobShowsItsPhaseAndAdmissionAndNoMeasurements()
    {
        var rows = JobDetailText.Rows(Job(2), English);
        Assert.Contains(new DetailRow("Phase", Job(2).PhaseText), rows);
        Assert.Contains(new DetailRow("Admission", "Waiting for memory headroom"), rows);
        Assert.Contains(new DetailRow("Measured usage", "No measurements available."), rows);
        Assert.DoesNotContain(rows, r => r.Label is "CPU cost" or "Started" or "Finished");
    }

    [Fact]
    public void AJobWithoutResourcesSaysSoAndAFinishedOneShowsWhenItEnded()
    {
        Assert.Equal(new DetailRow("Resources", "No measurements or predictions available."), JobDetailText.Rows(Job(4), English)[^1]);
        Assert.Contains(JobDetailText.Rows(Job(3), English), r => r.Label == "Finished");
    }

    [Fact]
    public void AnEmptyValueReadsNotProvided()
    {
        Assert.Equal("Not provided", JobDetailText.Shown(new DetailRow("Branch", "")));
        Assert.Equal("main", JobDetailText.Shown(new DetailRow("Branch", "main")));
    }

    [Fact]
    public void ATimestampHasAnAbbreviatedDateAndTheTimeWithSeconds()
    {
        var moment = new DateTimeOffset(2026, 12, 20, 15, 4, 5, TimeSpan.Zero);
        var local = moment.ToLocalTime();
        Assert.Equal($"{Month(local)} {local.Day}, {local.Year} at {local.ToString("T", English)}", Words.Timestamp(moment.ToString("O", CultureInfo.InvariantCulture), English));
        Assert.Equal("soon", Words.Timestamp("soon", English));
    }

    [Theory]
    [InlineData(1.0, "1 CPU core")]
    [InlineData(2.0, "2 CPU cores")]
    [InlineData(1.5, "1.5 CPU cores")]
    [InlineData(0.04, "0 CPU cores")]
    [InlineData(2.25, "2.3 CPU cores")]
    public void CoresAreOneDecimalAtMost(double value, string expected) => Assert.Equal(expected, Words.Cores(value, English));

    [Fact]
    public async Task TheLogTailIsTheLatest64KbAndSaysSoWhenItCutsTheStart()
    {
        var path = Path.Combine(Path.GetTempPath(), $"tail-{Guid.NewGuid():N}.log");
        try
        {
            await File.WriteAllTextAsync(path, "");
            Assert.Equal("No output yet.", await LogTail.ReadAsync(path));
            await File.WriteAllTextAsync(path, "first\nsecond\n");
            Assert.Equal("first\nsecond\n", await LogTail.ReadAsync(path));
            await File.WriteAllTextAsync(path, new string('a', LogTail.Limit) + "tail");
            var cut = await LogTail.ReadAsync(path);
            Assert.StartsWith("[Showing the latest 64 KB]\n\n", cut, StringComparison.Ordinal);
            Assert.EndsWith("tail", cut, StringComparison.Ordinal);
            Assert.Equal(LogTail.Limit, cut.Length - "[Showing the latest 64 KB]\n\n".Length);
        }
        finally { File.Delete(path); }
    }

    [Fact]
    public async Task ACutThroughAMultiByteCharacterStartsWithOneReplacementCharacter()
    {
        var path = Path.Combine(Path.GetTempPath(), $"tail-{Guid.NewGuid():N}.log");
        try
        {
            // A euro sign is three bytes; the 64 KB window starts on its last one.
            await File.WriteAllBytesAsync(path, [.. "€"u8.ToArray(), .. new string('a', LogTail.Limit - 1).Select(c => (byte)c)]);
            var cut = await LogTail.ReadAsync(path);
            Assert.StartsWith("[Showing the latest 64 KB]\n\n\uFFFDaaa", cut, StringComparison.Ordinal);
            Assert.Equal(1, cut.Count(c => c == '\uFFFD'));
        }
        finally { File.Delete(path); }
    }

    [Fact]
    public async Task ALogTheWorkerStillHoldsOpenCanBeRead()
    {
        var path = Path.Combine(Path.GetTempPath(), $"tail-{Guid.NewGuid():N}.log");
        try
        {
            await using var writer = new FileStream(path, FileMode.Create, FileAccess.Write, FileShare.Read);
            await writer.WriteAsync("working\n"u8.ToArray());
            await writer.FlushAsync();
            Assert.Equal("working\n", await LogTail.ReadAsync(path));
        }
        finally { File.Delete(path); }
    }

    [Fact]
    public void TheDrainBannerSaysWhenIntakeReopens()
    {
        var queue = Queue().Queue;
        var effect = queue.Actions!.Drain.Effect;
        var now = new DateTimeOffset(2026, 12, 20, 1, 0, 0, DateTimeOffset.Now.Offset);
        string Banner(DateTimeOffset until) => Words.DrainBanner(Draining(queue, until.ToString("O", CultureInfo.InvariantCulture)), now, English);
        Assert.Equal($"Draining until {now.AddHours(1).ToString("t", English)}. {effect}", Banner(now.AddHours(1)));
        Assert.Equal($"Draining until tomorrow {now.AddHours(23).ToString("t", English)}. {effect}", Banner(now.AddHours(23)));
        var later = now.AddHours(72);
        Assert.Equal($"Draining until {Month(later)} {later.Day}, {later.Year} at {later.ToString("t", English)}. {effect}", Banner(later));
        Assert.Equal($"Draining until soon. {effect}", Words.DrainBanner(Draining(queue, "soon"), now, English));
        Assert.Equal("Invalid drain file", Words.DrainBanner(Draining(queue, null, "Invalid drain file"), now, English));
    }

    private static QueueSummary Draining(QueueSummary queue, string? until, string? error = null)
    {
        var json = System.Text.Json.Nodes.JsonNode.Parse(Repository.Fixture("queue.json"))!.AsObject();
        var summary = json["queue"]!.AsObject();
        if (until is not null) summary["drainUntil"] = until;
        if (error is not null) summary["drainError"] = error;
        _ = queue;
        return StrictJson.Parse<Snapshot>(json.ToJsonString(), "drain").Queue;
    }

    [Fact]
    public void RowNamesReadLikeTheMacsCombinedRow()
    {
        var now = DateTimeOffset.Now;
        var fixture = StrictJson.Parse<Snapshot>(File.ReadAllText(Path.Combine(Repository.Root, "docs", "screenshots", "native-fixture.json")), "fixture");
        string Name(int id) => JobLine.AccessibleName(fixture.Jobs.Single(j => j.Id == id), now, English);
        Assert.Equal("Build API and run unit tests, Running, example-api, feature/search", Name(101));
        Assert.Equal("Position 1, Run browser tests, Waiting, for a free slot, example-web, fix/login", Name(102));
        Assert.Equal("Position 2, Typecheck client, Waiting, for a free slot, example-client, feature/dashboard", Name(103));
        // A finished job says its outcome, how long it ran and when; a paused one keeps the word the line itself carries.
        var finished = Queue().Jobs.Single(j => j.Id == 3);
        Assert.StartsWith($"{finished.Title}, {finished.StatusWord}, ran ", JobLine.AccessibleName(finished, now, English), StringComparison.Ordinal);
    }
}
