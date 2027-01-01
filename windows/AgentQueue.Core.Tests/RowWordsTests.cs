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
    private static Job Job(int id, double? elapsed = null, string? tone = null, bool noResources = false, bool noStart = false, bool? statusInLine = null)
    {
        var status = JsonNode.Parse(Repository.Fixture("queue.json"))!.AsObject();
        var node = status["jobs"]!.AsArray().First(j => (int)j!["id"]! == id)!;
        if (elapsed is { } seconds) node["startedAt"] = Now.AddSeconds(-seconds).ToString("O", CultureInfo.InvariantCulture);
        if (tone is not null) node["elapsedTone"] = tone;
        if (noResources) node["resources"] = null;
        if (noStart) node["startedAt"] = null;
        if (statusInLine is { } inLine) node["statusInLine"] = inLine;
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
        // Pause and Resume: command, row label, the button's accessible name and the menu item.
        var jobState = rows.GetProperty("jobState").EnumerateArray().ToList();
        Assert.Equal(2, jobState.Count);
        string?[][] expected = [["pause-job", RowWords.Pause, RowWords.PauseName(7), RowWords.PauseMenu], ["resume-job", RowWords.Resume, RowWords.ResumeName(7), RowWords.ResumeMenu]];
        for (var i = 0; i < 2; i++)
        {
            Assert.Equal(expected[i][0], jobState[i][0].GetString());
            Assert.Equal(expected[i][1], jobState[i][1].GetString());
            Assert.Equal(expected[i][2], Fill(jobState[i][2].GetString()!, 7));
            Assert.Equal(expected[i][3], jobState[i][3].GetString());
        }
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
    public void AnyToneGoSendsColoursTheOverrunLine()
    {
        var job = Job(1, elapsed: 600, tone: "critical");
        var elapsed = JobLine.Parts(job, Now, English).Single(p => p.Elapsed);
        Assert.Equal(Tone.Critical, elapsed.Tone);
        Assert.Contains("over ~", elapsed.Text, StringComparison.Ordinal);
        // The Mac's tip on an overrun, with the estimate as the line words it.
        Assert.Equal($"Running longer than its ~{elapsed.Text.Split("over ~")[1]} estimate", elapsed.Help);
    }

    // Go's statusInLine decides whether the line (and the row's name) says the status word; the old local rule (running and "running" state)
    // would answer the other way for both of these.
    [Fact]
    public void TheStatusWordFollowsGoNotTheState()
    {
        var plain = Job(1, statusInLine: true);
        Assert.Equal("Running", JobLine.Parts(plain, Now, English).First().Text);
        Assert.Equal(1, JobLine.AccessibleName(plain, Now, English).Split(", ").Count(w => w == "Running"));
        Assert.DoesNotContain(", Running, Running", JobLine.AccessibleName(plain, Now, English), StringComparison.Ordinal);
        var leased = Job(4, statusInLine: false);
        Assert.DoesNotContain(JobLine.Parts(leased, Now, English), p => p.Text == "Leased");
        Assert.Contains("Leased", JobLine.AccessibleName(leased, Now, English), StringComparison.Ordinal); // said once, in the name, where the line leaves it out
    }

    [Fact]
    public void TheDetailsWordsAreTheSharedOnes()
    {
        var detail = Copy("queueRows").GetProperty("detail");
        var heading = detail.GetProperty("heading").GetString()!;
        var first = heading.IndexOf("{}", StringComparison.Ordinal);
        Assert.Equal(string.Concat(heading.AsSpan(0, first), "7", heading.AsSpan(first + 2)).Replace("{}", "Running", StringComparison.Ordinal), DetailWords.Heading(7, "Running"));
        Assert.Equal(detail.GetProperty("labels").EnumerateArray().Select(l => l.GetString()), DetailWords.Labels);
        Assert.Equal(DetailWords.Done, detail.GetProperty("done").GetString());
        Assert.Equal(DetailWords.Refresh, detail.GetProperty("refresh").GetString());
        Assert.Equal(DetailWords.OpenLog, detail.GetProperty("openLog").GetString());
        Assert.Equal(DetailWords.Output, detail.GetProperty("output").GetString());
        Assert.Equal(DetailWords.Tail, detail.GetProperty("tail").GetString());
        Assert.Equal(DetailWords.NotProvided, detail.GetProperty("notProvided").GetString());
        Assert.Equal(DetailWords.NoMeasurements, detail.GetProperty("noMeasurements").GetString());
        Assert.Equal(DetailWords.NoResources, detail.GetProperty("noResources").GetString());
        Assert.Equal(DetailWords.Loading, detail.GetProperty("loading").GetString());
        Assert.Equal(DetailWords.NoLog, detail.GetProperty("noLog").GetString());
        Assert.Equal(detail.GetProperty("cannotRead").GetString()!.Replace("{}", "denied", StringComparison.Ordinal), DetailWords.CannotRead("denied"));
        Assert.Equal(DetailWords.Cut, detail.GetProperty("cut").GetString());
        Assert.Equal(DetailWords.NoOutput, detail.GetProperty("noOutput").GetString());
        Assert.Equal(Words.ShowFewer, Copy("queue")[3].GetString());
    }

    // Every fixture job's detail rows come in the shared order (an ordered subsequence of the labels).
    [Fact]
    public void TheDetailRowsComeInTheSharedOrder()
    {
        var order = Copy("queueRows").GetProperty("detail").GetProperty("labels").EnumerateArray().Select(l => l.GetString()!).ToList();
        foreach (var id in new[] { 1, 2, 3, 4 })
        {
            var at = -1;
            foreach (var label in JobDetailText.Rows(Job(id), English).Select(r => r.Label))
            {
                var next = order.IndexOf(label);
                Assert.True(next > at, $"job {id}: '{label}' is out of the shared order");
                at = next;
            }
        }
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
