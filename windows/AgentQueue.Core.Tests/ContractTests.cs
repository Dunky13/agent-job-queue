using System.Text.Json;
using AgentQueue.Core.Cli;
using AgentQueue.Core.Contract;

namespace AgentQueue.Core.Tests;

public class ContractTests
{
    private static readonly int[] DrainMinutes = [30, 60, 120, 240];

    [Fact]
    public void QueueFixtureParsesStrictly()
    {
        var snapshot = StrictJson.Parse<Snapshot>(Repository.Fixture("queue.json"), "status");
        Assert.Equal(4, snapshot.Jobs.Count);
        Assert.Equal("Running", snapshot.Jobs[0].StatusWord);
        Assert.Equal(Tone.Positive, snapshot.Jobs[0].Tone);
        Assert.Equal(JobList.Running, snapshot.Jobs[0].List);
        Assert.Equal(MarkState.Running, snapshot.Queue.Mark);
        Assert.Equal("1 running · 1 lease · 1 waiting", snapshot.Queue.ActiveText);
        Assert.True(snapshot.Jobs[0].Actions.Cancel.Visible);
        Assert.NotNull(snapshot.Jobs[0].Actions.Cancel.Confirm);
        Assert.False(snapshot.Jobs[1].Actions.Next.Visible);
        Assert.Equal("lease", snapshot.Jobs[1].Kind);
        Assert.NotNull(snapshot.Jobs[1].Meta);
        Assert.Equal(2, snapshot.Lanes!.Count);
    }

    [Fact]
    public void PauseAndResumeAreGosToOffer()
    {
        var snapshot = StrictJson.Parse<Snapshot>(Repository.Fixture("queue.json"), "status");
        var running = snapshot.Jobs[0];
        Assert.True(running.Actions.Pause.Visible && running.Actions.Pause.Enabled);
        Assert.False(running.Actions.Resume.Visible);
        Assert.Equal("Only a paused job can be resumed.", running.Actions.Resume.Reason);
        // A waiting job and a lease offer neither.
        Assert.All(snapshot.Jobs.Skip(1), job => Assert.False(job.Actions.Pause.Visible || job.Actions.Resume.Visible));
        Assert.Equal(["pause-job", "7", "--json"], QueueCommand.JobAction("pause-job", 7).Arguments);
        Assert.Equal(["resume-job", "7", "--json"], QueueCommand.JobAction("resume-job", 7).Arguments);
    }

    [Fact]
    public void APausedJobOffersResumeAndNotPause()
    {
        // Go's own paused job: the doneResults variant of the status contract.
        using var document = JsonDocument.Parse(Repository.Fixture("status-variants.json"));
        var snapshot = StrictJson.Parse<Snapshot>(document.RootElement.GetProperty("doneResults").GetRawText(), "status variant doneResults");
        var paused = snapshot.Jobs.Single(job => job.State == "paused");
        Assert.True(paused.Actions.Resume.Visible && paused.Actions.Resume.Enabled);
        Assert.False(paused.Actions.Pause.Visible);
        Assert.Equal("Only a running command can be paused.", paused.Actions.Pause.Reason);
        Assert.Equal(JobIcon.Paused, paused.Icon);
        Assert.True(paused.StatusInLine);
        Assert.Equal(["resume-job", paused.Id.ToString(System.Globalization.CultureInfo.InvariantCulture), "--json"], QueueCommand.JobAction("resume-job", paused.Id).Arguments);
    }

    [Fact]
    public void TheScreenshotFixtureParses()
    {
        var snapshot = StrictJson.Parse<Snapshot>(File.ReadAllText(Path.Combine(Repository.Root, "docs", "screenshots", "native-fixture.json")), "screenshot fixture");
        Assert.Equal([101, 102, 103], snapshot.Jobs.Select(j => j.Id));
        Assert.True(snapshot.Jobs[1].Actions.Start.Visible);
        Assert.NotNull(snapshot.Jobs[1].Actions.Start.Confirm);
    }

    [Fact]
    public void EveryStatusVariantParses()
    {
        using var document = JsonDocument.Parse(Repository.Fixture("status-variants.json"));
        var names = new List<string>();
        foreach (var variant in document.RootElement.EnumerateObject())
        {
            names.Add(variant.Name);
            var snapshot = StrictJson.Parse<Snapshot>(variant.Value.GetRawText(), $"status variant {variant.Name}");
            Assert.False(string.IsNullOrEmpty(snapshot.Queue.StatusWord), variant.Name);
            Assert.True(Enum.IsDefined(snapshot.Queue.Mark));
        }
        Assert.Equal(11, names.Count);
    }

    [Fact]
    public void QueueActionsComeFromGo()
    {
        var snapshot = StrictJson.Parse<Snapshot>(Repository.Fixture("queue.json"), "status");
        var actions = snapshot.Queue.Actions!;
        Assert.Equal(DrainMinutes, actions.Drain.Choices.Select(c => c.Value));
        Assert.Equal("Fixed", actions.Scheduling.Choices[0].Label);
        Assert.False(actions.Resume.Visible);
        Assert.Equal("The queue is not paused.", actions.Resume.Reason);
    }

    private static string WithQueueEdit(Action<System.Text.Json.Nodes.JsonObject> edit)
    {
        var root = System.Text.Json.Nodes.JsonNode.Parse(Repository.Fixture("queue.json"))!.AsObject();
        edit(root);
        return root.ToJsonString();
    }

    [Fact]
    public void AnUnknownMemberIsRefused()
    {
        var json = WithQueueEdit(root => root["queue"]!.AsObject()["extra"] = 1);
        Assert.Throws<ContractException>(() => StrictJson.Parse<Snapshot>(json, "status"));
        json = WithQueueEdit(root => root["jobs"]![0]!["actions"]!["cancel"]!.AsObject()["extra"] = true);
        Assert.Throws<ContractException>(() => StrictJson.Parse<Snapshot>(json, "status"));
    }

    [Fact]
    public void AMissingRequiredMemberIsRefused()
    {
        var json = WithQueueEdit(root => root["queue"]!.AsObject().Remove("statusWord"));
        var error = Assert.Throws<ContractException>(() => StrictJson.Parse<Snapshot>(json, "status"));
        Assert.Contains("statusWord", error.Message);
        json = WithQueueEdit(root => root["jobs"]![0]!.AsObject().Remove("exitCode"));
        Assert.Throws<ContractException>(() => StrictJson.Parse<Snapshot>(json, "status"));
    }

    [Fact]
    public void ANullNeverFillsANonNullableMember()
    {
        var json = WithQueueEdit(root => root["queue"]!.AsObject()["statusWord"] = null);
        Assert.Throws<ContractException>(() => StrictJson.Parse<Snapshot>(json, "status"));
        // A pointer Go writes may be null.
        var allowed = WithQueueEdit(root => root["queue"]!.AsObject()["limit"] = null);
        Assert.Null(StrictJson.Parse<Snapshot>(allowed, "status").Queue.Limit);
    }

    [Fact]
    public void MemberNamesMatchExactly()
    {
        var json = Repository.Fixture("queue.json").Replace("\"statusWord\": \"Running\"", "\"StatusWord\": \"Running\"", StringComparison.Ordinal);
        Assert.Throws<ContractException>(() => StrictJson.Parse<Snapshot>(json, "status"));
    }

    [Theory]
    [InlineData("")]
    [InlineData("not json")]
    [InlineData("{\"jobs\": []} trailing")]
    [InlineData("[]")]
    public void MalformedAnswersAreRefused(string json)
    {
        Assert.Throws<ContractException>(() => StrictJson.Parse<Snapshot>(json, "status"));
    }
}

public class ParserTests
{
    private static string Edit(Action<System.Text.Json.Nodes.JsonObject> edit)
    {
        var root = System.Text.Json.Nodes.JsonNode.Parse(Repository.Fixture("queue.json"))!.AsObject();
        edit(root);
        return root.ToJsonString();
    }

    [Theory]
    [InlineData("queue", "mark", "sleeping")]
    [InlineData("queue", "tone", "Positive")]
    [InlineData("queue", "tone", "purple")]
    public void AnUnknownEnumValueIsRefusedAtTheBoundary(string section, string member, string value)
    {
        var json = Edit(root => root[section]!.AsObject()[member] = value);
        Assert.Throws<ContractException>(() => SnapshotParser.Parse(json, "status"));
    }

    [Fact]
    public void AJobWithAnUnknownListOrIconIsRefusedNotDropped()
    {
        Assert.Throws<ContractException>(() => SnapshotParser.Parse(Edit(r => r["jobs"]![0]!.AsObject()["list"] = "archived"), "status"));
        Assert.Throws<ContractException>(() => SnapshotParser.Parse(Edit(r => r["jobs"]![0]!.AsObject()["icon"] = "sparkle"), "status"));
        Assert.Throws<ContractException>(() => SnapshotParser.Parse(Edit(r => r["scheduler"]!.AsObject()["mode"] = 1), "status"));
    }

    // The fields Go decides a row with are required and strict: a job without one, or with an elapsed tone the app does not know, is refused.
    [Theory]
    [InlineData("statusInLine")]
    [InlineData("countsAsFailure")]
    [InlineData("elapsedTone")]
    public void AJobWithoutAGoRowFieldIsRefused(string member)
    {
        Assert.Throws<ContractException>(() => SnapshotParser.Parse(Edit(r => r["jobs"]![0]!.AsObject().Remove(member)), "status"));
    }

    [Fact]
    public void AJobWithoutItsOpenLogActionOrWithAnUnknownElapsedToneIsRefused()
    {
        Assert.Throws<ContractException>(() => SnapshotParser.Parse(Edit(r => r["jobs"]![0]!["actions"]!.AsObject().Remove("openLog")), "status"));
        Assert.Throws<ContractException>(() => SnapshotParser.Parse(Edit(r => r["jobs"]![0]!.AsObject()["elapsedTone"] = "orange"), "status"));
    }

    // The deserializer does not apply nullable annotations to a list's elements, so a null job would reach the pages (and the duplicate-id check) as a null object.
    [Fact]
    public void ANullInsideAListIsRefusedAtTheBoundary()
    {
        Assert.Throws<ContractException>(() => SnapshotParser.Parse(Edit(r => r["jobs"]!.AsArray().Add(null)), "status"));
    }

    [Fact]
    public void ADuplicateMemberIsRefused()
    {
        var json = Repository.Fixture("queue.json").Replace("\"running\": 2,", "\"running\": 2, \"running\": 3,", StringComparison.Ordinal);
        Assert.Throws<ContractException>(() => SnapshotParser.Parse(json, "status"));
    }

    [Fact]
    public void ADuplicateJobIdIsRefused()
    {
        var json = Edit(root =>
        {
            var jobs = root["jobs"]!.AsArray();
            jobs.Add(jobs[0]!.DeepClone());
        });
        var error = Assert.Throws<ContractException>(() => SnapshotParser.Parse(json, "status"));
        Assert.Contains("appears 2 times", error.Message, StringComparison.Ordinal);
    }

    [Fact]
    public void ALeaseHasAllItsMembersOrNone()
    {
        Assert.NotNull(SnapshotParser.Parse(Repository.Fixture("queue.json"), "status"));
        var json = Edit(root => root["jobs"]![1]!.AsObject().Remove("renewedAt"));
        var error = Assert.Throws<ContractException>(() => SnapshotParser.Parse(json, "status"));
        Assert.Contains("lease members", error.Message, StringComparison.Ordinal);
    }

    [Fact]
    public void TheFingerprintIgnoresTheReadingTimeAndTheSchedulersTimestampsOnly()
    {
        var a = SnapshotParser.Fingerprint(Repository.Fixture("queue.json"));
        var b = SnapshotParser.Fingerprint(Edit(root =>
        {
            root["updatedAt"] = "2030-01-01T00:00:00Z";
            root["scheduler"]!.AsObject()["updatedAt"] = "2030-01-01T00:00:00Z";
            root["scheduler"]!["host"]!.AsObject()["sampledAt"] = 1_900_000_000;
        }));
        Assert.Equal(a, b);
        Assert.NotEqual(a, SnapshotParser.Fingerprint(Edit(root => root["queue"]!.AsObject()["running"] = 9)));
        // The Queue page's meters and the System page draw the host, the hogs and Go's words, so a change in them is a change.
        Assert.NotEqual(a, SnapshotParser.Fingerprint(Edit(root => root["scheduler"]!["host"]!.AsObject()["cpuBusyCores"] = 7.5)));
        Assert.NotEqual(a, SnapshotParser.Fingerprint(Edit(root => root["scheduler"]!["pressure"]!.AsObject()["word"] = "Pressure critical")));
    }
}
