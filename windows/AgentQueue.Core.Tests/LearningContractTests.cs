using System.Text.Json.Nodes;
using AgentQueue.Core.Cli;
using AgentQueue.Core.Contract;

namespace AgentQueue.Core.Tests;

/// <summary>
/// Learning's contract read as strictly as Go writes it: every recorded answer (<c>learning-*.json</c>, pinned by <c>TestLearningContractGolden</c>) reads, and a member
/// added, dropped, null where Go never writes null, or a word outside Go's vocabulary is refused and never shown. The same model reads a change's answer.
/// </summary>
public class LearningContractTests
{
    private static JsonObject Catalog() => JsonNode.Parse(Repository.Fixture("learning-catalog.json"))!.AsObject();

    private static JsonObject Detail() => JsonNode.Parse(Repository.Fixture("learning-significance.json"))!.AsObject();

    public static TheoryData<string> Catalogs() => ["learning-catalog.json", "learning-empty-catalog.json"];

    public static TheoryData<string> Details() => ["learning-detail.json", "learning-confident.json", "learning-family.json", "learning-members.json", "learning-pending.json", "learning-significance.json"];

    [Theory]
    [MemberData(nameof(Catalogs))]
    public void EveryRecordedCatalogReads(string name) => Assert.NotNull(LearningReader.Catalog(Repository.Fixture(name)));

    [Theory]
    [MemberData(nameof(Details))]
    public void EveryRecordedGroupReads(string name) => Assert.NotNull(LearningReader.Detail(Repository.Fixture(name)));

    [Fact]
    public void TheCatalogHoldsWhatGoWrote()
    {
        var catalog = LearningReader.Catalog(Repository.Fixture("learning-catalog.json"));
        Assert.Equal((7, 0, 3), (catalog.Total, catalog.Offset, catalog.Revision));
        Assert.Equal(["big", "legacy", "small"], catalog.Projects);
        var first = catalog.Profiles[0];
        Assert.Equal(("Edited tests", LearningConfidence.Unknown, Tone.Neutral, "Unknown confidence"), (first.Label, first.Confidence, first.ConfidenceTone, first.ConfidenceText));
        Assert.Equal((3.5, 4_294_967_296L), (first.CpuFloorCores, first.MemoryFloorBytes));
        // A null Go writes is read as null: a group that has not run has no last run and no floors.
        var bench = catalog.Profiles[1];
        Assert.Equal((null, null, null), (bench.LastRunAt, bench.MemoryFloorBytes, bench.CpuFloorCores));
        Assert.Equal("Controller has applied these corrections.", catalog.ControllerText);
        Assert.Equal(3, catalog.ControllerAppliedRevision);
    }

    [Fact]
    public void AGroupHoldsWhatGoWrote()
    {
        var detail = LearningReader.Detail(Repository.Fixture("learning-significance.json"));
        Assert.Equal((4, 4, 16), (detail.Revision, detail.Variants.Count, detail.Runs.Count));
        Assert.Equal([LearningPin.Significant, null, null], detail.Significance.Select(s => s.Pinned));
        Assert.Equal(LearningMetric.Memory, detail.Significance[1].Differences[0].Metric);
        Assert.Equal((1, 4, true), (detail.MemberPage.Limit, detail.MemberPage.Total, detail.Truncated.Members));
        Assert.Equal(LearningSource.Family, detail.Prediction!.Source);
        Assert.Null(detail.Message);
        Assert.Equal("dfb0ce618328c4b25b90490f7e9cacb9d24e319659da4410f4a24ecd5ef3cb46", LearningReader.Detail(Repository.Fixture("learning-family.json")).InspectedFamily);
    }

    // The answer to a change is the same model, with the sentence to show once it applied.
    [Fact]
    public void AChangesAnswerIsTheSameModelWithItsMessage()
    {
        var answer = Detail();
        answer["message"] = "Corrections saved.";
        var detail = LearningReader.Detail(answer.ToJsonString());
        Assert.Equal(("Corrections saved.", 4), (detail.Message, detail.Revision));
    }

    // ---- Refusals ----

    private static void RefusedCatalog(JsonNode catalog) => Assert.IsType<ContractException>(Record.Exception(() => LearningReader.Catalog(catalog.ToJsonString())));

    private static void RefusedDetail(JsonNode detail) => Assert.IsType<ContractException>(Record.Exception(() => LearningReader.Detail(detail.ToJsonString())));

    private static void RefusedText(Action read) => Assert.IsType<ContractException>(Record.Exception(read));

    [Theory]
    [InlineData("profiles.0", "extra")]
    [InlineData("rules", "extra")]
    [InlineData("", "extra")]
    public void AnAddedCatalogMemberIsRefused(string path, string name)
    {
        var catalog = Catalog();
        Node(catalog, path)[name] = 1;
        RefusedCatalog(catalog);
    }

    private static JsonObject Node(JsonObject root, string path) =>
        path.Length == 0 ? root : path.Split('.').Aggregate((JsonNode)root, (node, step) => int.TryParse(step, out var index) ? node.AsArray()[index]! : node[step]!).AsObject();

    public static TheoryData<string> CatalogMembers() => [.. Catalog().Select(p => p.Key)];

    [Theory]
    [MemberData(nameof(CatalogMembers))]
    public void ADroppedCatalogMemberIsRefused(string name)
    {
        var catalog = Catalog();
        catalog.Remove(name);
        RefusedCatalog(catalog);
    }

    public static TheoryData<string> ProfileMembers() => [.. Catalog()["profiles"]![0]!.AsObject().Select(p => p.Key)];

    [Theory]
    [MemberData(nameof(ProfileMembers))]
    public void ADroppedGroupMemberIsRefusedAndAnAddedOneToo(string name)
    {
        var dropped = Catalog();
        dropped["profiles"]![0]!.AsObject().Remove(name);
        RefusedCatalog(dropped);
        var added = Catalog();
        added["profiles"]![0]!.AsObject()["another"] = true;
        RefusedCatalog(added);
    }

    public static TheoryData<string> Nullable() => ["cpuFloorCores", "lastRunAt", "memoryFloorBytes"];

    [Theory]
    [MemberData(nameof(Nullable))]
    public void ANullableMemberMayBeNullButNeverMissing(string name)
    {
        var catalog = Catalog();
        catalog["profiles"]![0]!.AsObject()[name] = null;
        Assert.NotNull(LearningReader.Catalog(catalog.ToJsonString()));
        catalog["profiles"]![0]!.AsObject().Remove(name);
        RefusedCatalog(catalog);
    }

    public static TheoryData<string> NeverNull() => ["label", "id", "project", "tool", "operation", "confidenceText", "significantFeatures", "peakCpuCores", "successCount", "confidence", "confidenceTone"];

    [Theory]
    [MemberData(nameof(NeverNull))]
    public void ANullWhereGoNeverWritesOneIsRefused(string name)
    {
        var catalog = Catalog();
        catalog["profiles"]![0]!.AsObject()[name] = null;
        RefusedCatalog(catalog);
    }

    [Fact]
    public void ANullListElementIsRefused()
    {
        var catalog = Catalog();
        catalog["projects"]!.AsArray().Add(null);
        RefusedCatalog(catalog);
    }

    [Theory]
    [InlineData("tool", "ruby")]
    [InlineData("operation", "deploy")]
    [InlineData("confidence", "certain")]
    [InlineData("confidenceTone", "purple")]
    [InlineData("tool", "Go")]
    [InlineData("label", 3)]
    [InlineData("successCount", 1.5)]
    [InlineData("successCount", "4")]
    [InlineData("id", "")]
    public void AWordOutsideGosVocabularyOrAWrongTypeIsRefused(string name, object value)
    {
        var catalog = Catalog();
        catalog["profiles"]![0]!.AsObject()[name] = JsonValue.Create(value);
        RefusedCatalog(catalog);
    }

    [Fact]
    public void ADuplicateGroupAndAnOversizedProjectListAndANonPageAreRefused()
    {
        var duplicate = Catalog();
        duplicate["profiles"]!.AsArray().Add(duplicate["profiles"]![0]!.DeepClone());
        RefusedCatalog(duplicate);

        var many = Catalog();
        many["projects"] = new JsonArray([.. Enumerable.Range(0, 501).Select(i => (JsonNode)JsonValue.Create($"project {i}")!)]);
        RefusedCatalog(many);
        many["projects"] = new JsonArray([.. Enumerable.Range(0, 500).Select(i => (JsonNode)JsonValue.Create($"project {i}")!)]);
        Assert.Equal(500, LearningReader.Catalog(many.ToJsonString()).Projects.Count);

        foreach (var (name, value) in new (string, int)[] { ("offset", -1), ("total", -1), ("limit", 0), ("limit", -5) })
        {
            var page = Catalog();
            page[name] = value;
            RefusedCatalog(page);
        }
    }

    public static TheoryData<string> DetailMembers() => [.. Detail().Select(p => p.Key)];

    [Theory]
    [MemberData(nameof(DetailMembers))]
    public void ADroppedGroupDetailMemberIsRefused(string name)
    {
        var detail = Detail();
        detail.Remove(name);
        RefusedDetail(detail);
    }

    [Theory]
    [InlineData("memberPage")]
    [InlineData("truncated")]
    [InlineData("rules")]
    [InlineData("members.0")]
    [InlineData("members.0.measurements")]
    [InlineData("variants.0")]
    [InlineData("runs.0")]
    [InlineData("significance.0")]
    [InlineData("significance.1.differences.0")]
    [InlineData("prediction")]
    public void AnAddedGroupMemberIsRefusedAtEveryDepth(string path)
    {
        var detail = Detail();
        Node(detail, path)["another"] = 1;
        RefusedDetail(detail);
    }

    [Theory]
    [InlineData("significance.0.pinned", "pinned")]
    [InlineData("significance.1.differences.0.metric", "weight")]
    [InlineData("prediction.source", "guess")]
    [InlineData("prediction.confidence", "sure")]
    [InlineData("members.0.tool", "ruby")]
    [InlineData("members.0.operation", "deploy")]
    [InlineData("profile.operation", "deploy")]
    public void AWordOutsideGosVocabularyInAGroupIsRefused(string path, string value)
    {
        var detail = Detail();
        var (parent, name) = (path[..path.LastIndexOf('.')], path[(path.LastIndexOf('.') + 1)..]);
        Node(detail, parent)[name] = value;
        RefusedDetail(detail);
    }

    [Fact]
    public void ADuplicateWorkloadVariantRunAndParameterIsRefused()
    {
        foreach (var list in new[] { "members", "variants", "runs", "significance" })
        {
            var detail = Detail();
            var items = detail[list]!.AsArray();
            Assert.NotEmpty(items);
            items.Add(items[0]!.DeepClone());
            RefusedDetail(detail);
        }
    }

    [Fact]
    public void AnUnknownDetailMemberAndAnOldAnswerAreRefused()
    {
        var detail = Detail();
        detail["another"] = 1;
        RefusedDetail(detail);
        // The answer to a change that is only a revision is not a group: the one model refuses it.
        RefusedText(() => LearningReader.Detail("""{"revision": 2}"""));
        RefusedText(() => LearningReader.Detail("[]"));
        RefusedText(() => LearningReader.Catalog("not json"));
    }

    [Fact]
    public void AnOptionalMemberIsTheOnlyOneGoMayLeaveOut()
    {
        // Go leaves inspectedFamily and message out when empty (omitempty); nothing else.
        var detail = Detail();
        Assert.False(detail.ContainsKey("message") || detail.ContainsKey("inspectedFamily"));
        Assert.NotNull(LearningReader.Detail(detail.ToJsonString()));
    }

    // ---- The commands ----

    private static string Line(QueueCommand command) => string.Join(' ', command.Arguments);

    [Fact]
    public void TheListIsAskedAsTheMacAsksIt()
    {
        Assert.Equal("profiles list --offset 0 --limit 50 --query  --json", Line(QueueCommand.ProfilesList(0, 50, "", new LearningFilter())));
        Assert.Equal("profiles list --offset 100 --limit 50 --query go tests --project big --tool go --confidence low --significant --json",
            Line(QueueCommand.ProfilesList(100, 50, "go tests", new LearningFilter("big", "go", "low", true))));
        // A page is never negative.
        Assert.Equal(["profiles", "list", "--offset", "0", "--limit", "50", "--query", "", "--json"], QueueCommand.ProfilesList(-50, 50, "", new LearningFilter()).Arguments);
        // A search with a space is one argument, never split by a shell: there is none.
        Assert.Contains("go tests", QueueCommand.ProfilesList(0, 50, "go tests", new LearningFilter()).Arguments);
        Assert.True(QueueCommand.ProfilesList(0, 50, "", new LearningFilter()).DecodesStructuredErrors);
        Assert.Null(QueueCommand.ProfilesList(0, 50, "", new LearningFilter()).Input);
    }

    [Fact]
    public void AGroupIsAskedForAsTheMacAsksForIt()
    {
        Assert.Equal("profiles show abc --json", Line(QueueCommand.ProfilesShow("abc")));
        Assert.Equal("profiles show abc --members-query race --members-offset 256 --json", Line(QueueCommand.ProfilesShow("abc", ("race", 256))));
        Assert.Equal("profiles show abc --members-query  --members-offset 0 --json", Line(QueueCommand.ProfilesShow("abc", ("", -1))));
        Assert.True(QueueCommand.ProfilesShow("abc").DecodesStructuredErrors);
    }

    // ---- The backend over the controller ----

    private sealed class Runner(Func<IReadOnlyList<string>, string> answer) : IProcessRunner
    {
        public List<string> Lines { get; } = [];

        public Task<ProcessResult> RunAsync(string executable, IReadOnlyList<string> arguments, string? input, TimeSpan timeout, CancellationToken cancellation)
        {
            Lines.Add(string.Join(' ', arguments));
            return Task.FromResult(new ProcessResult(0, answer(arguments)));
        }
    }

    private static LearningBackend BackendOver(Runner runner)
    {
        var directory = Directory.CreateTempSubdirectory("learning-backend-");
        File.WriteAllText(Path.Combine(directory.FullName, "agent-heavy.exe"), "");
        return new LearningBackend(new QueueClient(directory.FullName, runner));
    }

    [Fact]
    public async Task AListPastTheEndShowsTheLastPageThatExists()
    {
        // A merge can shrink the list below the page being read: the backend reads the last page that exists.
        var runner = new Runner(arguments =>
        {
            var catalog = Catalog();
            var offset = int.Parse(arguments[arguments.ToList().IndexOf("--offset") + 1], System.Globalization.CultureInfo.InvariantCulture);
            catalog["offset"] = offset;
            catalog["total"] = 120;
            if (offset >= 120) catalog["profiles"] = new JsonArray();
            return catalog.ToJsonString();
        });
        var page = await (BackendOver(runner).CatalogAsync(150, "", new LearningFilter(), CancellationToken.None)).Bounded();
        Assert.Equal(["profiles list --offset 150 --limit 50 --query  --json", "profiles list --offset 100 --limit 50 --query  --json"], runner.Lines);
        Assert.Equal(100, page.Offset);
    }

    [Fact]
    public async Task AGroupThatAnswersForAnotherGroupIsNotShownAsTheOneAsked()
    {
        var detail = Repository.Fixture("learning-detail.json");
        var runner = new Runner(_ => detail);
        var backend = BackendOver(runner);
        var asked = LearningReader.Detail(detail).Profile.Id;
        Assert.Equal(asked, (await backend.DetailAsync(asked, null, CancellationToken.None)).Profile.Id);
        var failure = await (Assert.ThrowsAsync<ClientException>(() => backend.DetailAsync(new string('a', 64), null, CancellationToken.None))).Bounded();
        Assert.Equal(LearningBackend.OtherWorkload, failure.Message);
    }
}
