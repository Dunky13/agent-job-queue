using System.Globalization;
using System.Text.Json;
using System.Text.Json.Nodes;
using AgentQueue.Core.Contract;
using AgentQueue.Core.Shell;

namespace AgentQueue.Core.Tests;

/// <summary>The Queue rows' words and fields, pinned to the shared record (<c>ui-copy.json</c>) the Mac, Linux and the Go tests read too.</summary>
public class RowWordsTests
{
    private static readonly CultureInfo English = CultureInfo.GetCultureInfo("en-US");
    private static readonly DateTimeOffset Now = new(2026, 12, 20, 12, 0, 0, TimeSpan.Zero);

    private static JsonElement Copy(string key) => JsonDocument.Parse(Repository.Fixture("ui-copy.json")).RootElement.GetProperty(key).Clone();

    private static string Fill(string template, int id) => template.Replace("{}", id.ToString(CultureInfo.InvariantCulture), StringComparison.Ordinal);

    // The job as the shared fixture has it, with the fields a case edits: when it started and Go's elapsed tone.
    private static Job Job(int id, double? elapsed = null, string? tone = null, bool noResources = false, bool noStart = false)
    {
        var status = JsonNode.Parse(Repository.Fixture("queue.json"))!.AsObject();
        var node = status["jobs"]!.AsArray().First(j => (int)j!["id"]! == id)!;
        if (elapsed is { } seconds) node["startedAt"] = Now.AddSeconds(-seconds).ToString("O", CultureInfo.InvariantCulture);
        if (tone is not null) node["elapsedTone"] = tone;
        if (noResources) node["resources"] = null;
        if (noStart) node["startedAt"] = null;
        return StrictJson.Parse<Snapshot>(status.ToJsonString(), "status").Jobs.Single(j => j.Id == id);
    }

    [Fact]
    public void TheRowsWordsAreTheSharedOnes()
    {
        var rows = Copy("queueRows");
        var actions = rows.GetProperty("actions").EnumerateArray().ToList();
        string[] short_ = [RowWords.RunNext, RowWords.StartNow, RowWords.Cancel];
        Func<int, string>[] names = [RowWords.RunNextName, RowWords.StartNowName, RowWords.CancelName];
        for (var i = 0; i < actions.Count; i++)
        {
            Assert.Equal(actions[i][1].GetString(), short_[i]);
            Assert.Equal(Fill(actions[i][2].GetString()!, 7), names[i](7));
        }
        Assert.Equal(3, actions.Count);
        Assert.Equal(RowWords.OpenLog, rows.GetProperty("openLog")[0].GetString());
        Assert.Equal(Fill(rows.GetProperty("openLog")[1].GetString()!, 7), RowWords.OpenLogName(7));
        Assert.Equal(Fill(rows.GetProperty("rowHelp").GetString()!, 7), RowWords.RowHelp(7));
        Assert.Equal(Fill(rows.GetProperty("position").GetString()!, 2), RowWords.Position(2));
        Assert.Equal(rows.GetProperty("menu").EnumerateArray().Select(m => m.GetString()), RowWords.Menu);
        Assert.Equal(RowWords.Snippet, rows.GetProperty("snippet").GetString());
        Assert.Equal(RowWords.CopyCommand, rows.GetProperty("copyCommand").GetString());
        var sections = rows.GetProperty("sections").EnumerateArray().Select(s => (s[0].GetString()!, s[1].GetString()!)).ToList();
        Assert.Equal([RowWords.Running, RowWords.Waiting, RowWords.Finished], sections);
        var empty = rows.GetProperty("empty");
        (string, string) Pair(string name) => (empty.GetProperty(name)[0].GetString()!, empty.GetProperty(name)[1].GetString()!);
        Assert.Equal(RowWords.Paused, Pair("paused"));
        Assert.Equal(RowWords.Idle, Pair("idle"));
        Assert.Equal(RowWords.WaitingOnly, Pair("waitingOnly"));
        Assert.Equal(RowWords.NoWaiting, Pair("noWaiting"));
        Assert.Equal(RowWords.NoFinished, Pair("noFinished"));
    }

    [Fact]
    public void TheDetailLineIsWhatGoSaysItIs()
    {
        var cases = Copy("detailLines").EnumerateArray().ToList();
        Assert.NotEmpty(cases);
        foreach (var item in cases)
        {
            var elapsed = item.TryGetProperty("elapsed", out var e) ? e.GetDouble() : (double?)null;
            var tone = item.TryGetProperty("elapsedTone", out var t) ? t.GetString() : null;
            var job = Job(item.GetProperty("id").GetInt32(), elapsed, tone);
            var line = string.Join(" ", JobLine.Parts(job, Now, English).Select(p => p.Text)).Replace('\u202f', ' ');
            if (item.TryGetProperty("text", out var text)) Assert.Equal(text.GetString(), line);
            else Assert.StartsWith(item.GetProperty("prefix").GetString(), line, StringComparison.Ordinal);
            // The caution colour is Go's elapsedTone, not a comparison made here.
            if (tone == "caution") Assert.Contains(JobLine.Parts(job, Now, English), p => p.Elapsed && p.Tone == Tone.Caution);
            if (tone == "neutral") Assert.DoesNotContain(JobLine.Parts(job, Now, English), p => p.Tone == Tone.Caution);
        }
    }

    [Fact]
    public void TheElapsedColourFollowsGoNotTheClock()
    {
        // Past its estimate by the clock, but Go says neutral: the row stays neutral until the next reading.
        var late = Job(1, elapsed: 600, tone: "neutral");
        Assert.DoesNotContain(JobLine.Parts(late, Now, English), p => p.Tone == Tone.Caution);
        var early = Job(1, elapsed: 10, tone: "caution");
        Assert.Contains(JobLine.Parts(early, Now, English), p => p.Elapsed && p.Tone == Tone.Caution);
    }

    [Fact]
    public void TheRowNameIsTheSharedTemplate()
    {
        var name = Copy("rowName");
        Assert.Equal(", ", name.GetProperty("separator").GetString());
        foreach (var item in name.GetProperty("cases").EnumerateArray())
        {
            var edited = item.TryGetProperty("edit", out _);
            var job = Job(item.GetProperty("id").GetInt32(), noResources: edited, noStart: edited);
            var actual = JobLine.AccessibleName(job, Now, English).Replace('\u202f', ' ');
            if (item.TryGetProperty("text", out var text)) Assert.Equal(text.GetString(), actual);
            else
            {
                Assert.StartsWith(item.GetProperty("prefix").GetString(), actual, StringComparison.Ordinal);
                Assert.EndsWith(item.GetProperty("suffix").GetString(), actual, StringComparison.Ordinal);
            }
        }
    }

    [Fact]
    public void TheDatesAreTheSharedCases()
    {
        foreach (var item in Copy("dates").GetProperty("cases").EnumerateArray())
        {
            var at = DateTimeOffset.Parse(item.GetProperty("at").GetString()!, CultureInfo.InvariantCulture);
            var now = DateTimeOffset.Parse(item.GetProperty("now").GetString()!, CultureInfo.InvariantCulture);
            // Pinned to UTC, as the shared record says.
            // ICU writes a narrow no-break space before AM/PM where Windows writes a plain one; the words are the same.
            static string Plain(string text) => text.Replace('\u202f', ' ');
            Assert.Equal(item.GetProperty("detail").GetString(), Plain(Words.Timestamp(at.ToString("O", CultureInfo.InvariantCulture), English, TimeZoneInfo.Utc)));
            Assert.Equal(item.GetProperty("finished").GetString(), Plain(Words.FinishedAt(at, now.UtcDateTime, English, TimeZoneInfo.Utc)));
        }
    }
}
