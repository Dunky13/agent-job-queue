using System.Runtime.InteropServices;
using System.Text.Json;
using System.Text.Json.Nodes;
using AgentQueue.Core.Cli;
using AgentQueue.Core.Contract;
using AgentQueue.Core.Shell;

namespace AgentQueue.Core.Tests;

/// <summary>
/// Ask agent's contract, words and operations against the answers Go writes (<c>assist-prepared.json</c> and <c>assist-result.json</c>, pinned by
/// <c>TestAssistContractGolden</c>; never edited by hand, only read, and changed in memory where a test needs a variant).
/// </summary>
public sealed class AssistTests
{
    private static AssistPrepared Prepared() => AssistReader.Prepared(Repository.Fixture("assist-prepared.json"));

    private static AssistResult Answer() => AssistReader.Result(Repository.Fixture("assist-result.json"));

    private static string Edited(string fixture, Action<JsonObject> edit)
    {
        var root = JsonNode.Parse(Repository.Fixture(fixture))!.AsObject();
        edit(root);
        return root.ToJsonString();
    }

    private static AssistSuggestion Suggestion(string json) =>
        AssistReader.Result($"{{\"version\":1,\"summary\":\"\",\"suggestions\":[{json}]}}").Suggestions[0];

    // ---- The contract ---------------------------------------------------------------------------------------------------------------------

    [Fact]
    public void GosReportIsReadAsGoWroteIt()
    {
        var prepared = Prepared();
        Assert.Equal("/usr/local/bin/claude", prepared.Command[0]);
        // The preset's empty argument is an argument: `--tools ""`.
        Assert.Equal(["-p", "--tools", ""], prepared.Command.Skip(1).Take(3));
        Assert.True(prepared.Preset);
        Assert.Equal("claude", prepared.Runner);
        Assert.Equal(["Codex", "Claude Code"], prepared.Runners.Select(r => r.Name));
        Assert.Equal("Claude Code", prepared.RunnerName);
        Assert.Equal(1, prepared.Revision);
        Assert.Equal(3, prepared.Machine.Limit);
        Assert.Null(prepared.Machine.Brake);
        Assert.Equal((20, 10), (prepared.Machine.HeadroomMemoryPercent, prepared.Machine.HeadroomCpuPercent));
        Assert.Equal(["g1", "g2", "g3"], prepared.Groups!.Keys.Order());
        Assert.Equal("other-private-repo", prepared.Group("g1")!.Project);
        Assert.Null(prepared.Group("g1")!.MemoryFloorBytes);
        Assert.Equal("g2", prepared.Workload("w2")!.Group);
        Assert.Equal("script:deploy-alice-prod", prepared.RealFeature("script:script-1"));
        Assert.Equal("flag:-race", prepared.RealFeature("flag:-race"));
        Assert.StartsWith("You are helping tune Agent Queue", prepared.Prompt, StringComparison.Ordinal);
        Assert.Null(prepared.Group("g9"));
    }

    [Fact]
    public void GosAnswerIsReadAsGoWroteIt()
    {
        var answer = Answer();
        Assert.Equal("Two groups look alike.", answer.Summary);
        Assert.Equal([AssistKind.Merge, AssistKind.Split, AssistKind.Label, AssistKind.Limit, AssistKind.Headroom, AssistKind.Note, AssistKind.Pin], answer.Suggestions.Select(s => s.Kind));
        // Go leaves a member out when it is empty, so a suggestion has only its kind's members.
        Assert.Equal(["g1", "g2"], answer.Suggestions[0].Groups);
        Assert.Null(answer.Suggestions[0].Workload);
        Assert.Equal((25, 15), (answer.Suggestions[4].MemoryPercent, answer.Suggestions[4].CpuPercent));
        // The harness's words are text: this one is a tag, and stays one.
        Assert.Equal("<b>Browser</b>", answer.Suggestions[5].Title);
    }

    public static TheoryData<string> RequiredReportMembers() => ["command", "features", "groups", "machine", "preset", "prompt", "revision", "runner", "runners", "workloads"];

    [Theory]
    [MemberData(nameof(RequiredReportMembers))]
    public void AMemberGoAlwaysWritesCannotBeMissing(string member) =>
        Assert.Throws<ContractException>(() => AssistReader.Prepared(Edited("assist-prepared.json", root => root.Remove(member))));

    [Theory]
    [InlineData("machine", "brake")]
    [InlineData("machine", "limit")]
    [InlineData("machine", "mode")]
    [InlineData("machine", "floorOverHeadroom")]
    [InlineData("groups.g1", "cpuFloorCores")]
    [InlineData("groups.g1", "memoryFloorBytes")]
    [InlineData("groups.g1", "project")]
    [InlineData("workloads.w1", "family")]
    [InlineData("runners.0", "name")]
    public void AMemberOfANestedObjectCannotBeMissingEither(string parent, string member)
    {
        JsonObject Find(JsonObject root) => parent.Split('.').Aggregate((JsonNode)root, (node, key) => int.TryParse(key, out var index) ? node.AsArray()[index]! : node[key]!).AsObject();
        Assert.Throws<ContractException>(() => AssistReader.Prepared(Edited("assist-prepared.json", root => Find(root).Remove(member))));
    }

    [Fact]
    public void NullIsAValueForAMemberGoMayLeaveEmpty()
    {
        var prepared = AssistReader.Prepared(Edited("assist-prepared.json", root => root["machine"]!["limit"] = null));
        Assert.Null(prepared.Machine.Limit);
        Assert.Equal("none", AssistApply.Effect(Suggestion("""{"kind":"limit","limit":2,"rationale":"r","title":"t"}"""), prepared)[6..10]);
    }

    [Theory]
    [InlineData("")]
    [InlineData("machine")]
    [InlineData("groups.g1")]
    [InlineData("workloads.w1")]
    [InlineData("runners.0")]
    public void AMemberTheContractDoesNotNameIsRefused(string parent)
    {
        JsonObject Find(JsonObject root) => parent.Length == 0 ? root : parent.Split('.').Aggregate((JsonNode)root, (node, key) => int.TryParse(key, out var index) ? node.AsArray()[index]! : node[key]!).AsObject();
        Assert.Throws<ContractException>(() => AssistReader.Prepared(Edited("assist-prepared.json", root => Find(root)["added"] = 1)));
    }

    [Fact]
    public void ANilMapGoWritesAsNullIsEmpty()
    {
        var prepared = AssistReader.Prepared(Edited("assist-prepared.json", root => { root["groups"] = null; root["workloads"] = null; root["features"] = null; }));
        Assert.Null(prepared.Group("g1"));
        Assert.Null(prepared.Workload("w1"));
        Assert.Equal("script:script-1", prepared.RealFeature("script:script-1"));
    }

    [Fact]
    public void AReportThatCannotBeShownOrRunIsRefused()
    {
        Assert.Throws<ContractException>(() => AssistReader.Prepared(Edited("assist-prepared.json", root => root["command"] = new JsonArray())));
        Assert.Throws<ContractException>(() => AssistReader.Prepared(Edited("assist-prepared.json", root => root["command"] = new JsonArray(""))));
        Assert.Throws<ContractException>(() => AssistReader.Prepared(Edited("assist-prepared.json", root => root["prompt"] = "")));
        Assert.Throws<ContractException>(() => AssistReader.Prepared(Edited("assist-prepared.json", root => root["runner"] = "gemini")));
        Assert.Throws<ContractException>(() => AssistReader.Prepared("[]"));
    }

    [Theory]
    [InlineData("wipe")]
    [InlineData("Merge")]
    [InlineData("")]
    public void AKindGoDoesNotNameIsRefusedAndIsNotANote(string kind)
    {
        var json = Edited("assist-result.json", root => root["suggestions"]!.AsArray()[0]!["kind"] = kind);
        Assert.Throws<ContractException>(() => AssistReader.Result(json));
    }

    [Fact]
    public void AnAnswerGoWouldNotWriteIsRefused()
    {
        Assert.Throws<ContractException>(() => AssistReader.Result(Edited("assist-result.json", root => root["version"] = 2)));
        Assert.Throws<ContractException>(() => AssistReader.Result(Edited("assist-result.json", root => root.Remove("summary"))));
        Assert.Throws<ContractException>(() => AssistReader.Result(Edited("assist-result.json", root => root.Remove("suggestions"))));
        Assert.Throws<ContractException>(() => AssistReader.Result(Edited("assist-result.json", root => root["added"] = 1)));
        Assert.Throws<ContractException>(() => AssistReader.Result(Edited("assist-result.json", root => root["suggestions"]!.AsArray()[0]!.AsObject().Remove("rationale"))));
        Assert.Throws<ContractException>(() => AssistReader.Result(Edited("assist-result.json", root => root["suggestions"]!.AsArray()[0]!["added"] = 1)));
        Assert.Throws<ContractException>(() => AssistReader.Result(Edited("assist-result.json", root => root["suggestions"]!.AsArray()[3]!["limit"] = "2")));
        Assert.Throws<ContractException>(() => AssistReader.Result(Edited("assist-result.json", root => root["suggestions"]!.AsArray().Add(null))));
    }

    // ---- The commands ---------------------------------------------------------------------------------------------------------------------

    [Fact]
    public void TheCommandsAreTheMacs()
    {
        Assert.Equal(["assist", "prepare", "--json"], QueueCommand.AssistPrepare(null, false).Arguments);
        Assert.Equal(["assist", "prepare", "--runner", "codex", "--names", "--json"], QueueCommand.AssistPrepare("codex", true).Arguments);
        Assert.Equal(["assist", "parse", @"C:\answer.txt", "--json"], QueueCommand.AssistParse(@"C:\answer.txt").Arguments);
        var change = QueueCommand.ProfilesChange("merge", "abc", """{"revision":1}""");
        Assert.Equal(["profiles", "merge", "abc", "--json"], change.Arguments);
        Assert.Equal("""{"revision":1}""", change.Input);
        Assert.True(change.DecodesStructuredErrors);
        // Reading a report runs no harness: the command line has nothing that could.
        Assert.DoesNotContain(QueueCommand.AssistPrepare("claude", true).Arguments, a => a is "run" or "send");
    }

    // ---- What Apply says and does -------------------------------------------------------------------------------------------------------

    [Fact]
    public void EachEffectIsBuiltFromTheReportsNamesAndNotTheHarnessWords()
    {
        var prepared = Prepared();
        var effects = Answer().Suggestions.Where(s => s.Kind != AssistKind.Note).Select(s => AssistApply.Effect(s, prepared)).ToList();
        Assert.Equal(
        [
            "Merge ‘label-LABELSECRET’ (other-private-repo) into ‘go test ./... AWS_SECRET_ACCESS_KEY=ENVSECRET’ (acme-secret-project)",
            "Split ‘pnpm build --password hunter2’ out of ‘label-LABELSECRET’ (other-private-repo)",
            "Rename ‘deploy --token=sk-ARGVSECRET /Volumes/alice/private/repo’ (acme-secret-project) to ‘Go tests’",
            "Limit 3 → 2",
            "Headroom memory 20% → 25%, CPU 10% → 15%",
            // The pseudonym of a feature is mapped back to the real one: the harness only ever saw script:script-1.
            "Pin script:deploy-alice-prod as significant for ‘label-LABELSECRET’ (other-private-repo)",
        ], effects);
    }

    [Fact]
    public void ANoteHasNothingToApply()
    {
        var note = Answer().Suggestions.Single(s => s.Kind == AssistKind.Note);
        Assert.Equal(AssistWords.NoteOnly, Assert.Throws<ClientException>(() => AssistApply.Effect(note, Prepared())).Message);
        Assert.Equal(AssistWords.NoteOnly, Assert.Throws<ClientException>(() => AssistApply.Commands(note, Prepared(), 1)).Message);
    }

    [Fact]
    public void EachKindIsOneExistingOperationWithTheRevisionAndRealIds()
    {
        var prepared = Prepared();
        var suggestions = Answer().Suggestions;
        string Line(AssistSuggestion s) => string.Join(" | ", AssistApply.Commands(s, prepared, 1).Select(c => string.Join(' ', c.Arguments) + (c.Input is null ? "" : " " + c.Input)));
        var g1 = prepared.Group("g1")!.Id;
        var g2 = prepared.Group("g2")!.Id;
        Assert.Equal($$"""profiles merge {{g1}} --json {"revision":1,"targetId":"{{g2}}"}""", Line(suggestions[0]));
        Assert.Equal($$"""profiles split {{g1}} --json {"revision":1,"family":"{{prepared.Workload("w1")!.Family}}"}""", Line(suggestions[1]));
        // Edit replaces the floors too: it keeps the ones the report saw, and a missing floor is an explicit null, which Go requires.
        Assert.Equal($$"""profiles edit {{prepared.Group("g3")!.Id}} --json {"revision":1,"label":"Go tests","memoryFloorBytes":null,"cpuFloorCores":null}""", Line(suggestions[2]));
        Assert.Equal("limit 2 --json", Line(suggestions[3]));
        Assert.Equal("settings set headroom.memory 25 --json | settings set headroom.cpu 15 --json", Line(suggestions[4]));
        Assert.Equal($$"""profiles significance {{g1}} --json {"revision":1,"feature":"script:deploy-alice-prod","pin":"significant"}""", Line(suggestions[6]));
        // The revision is the sheet's: a change made by this sheet moves it.
        Assert.Contains("\"revision\":4,", AssistApply.Commands(suggestions[0], prepared, 4)[0].Input, StringComparison.Ordinal);
    }

    [Fact]
    public void AnEditKeepsTheFloorsTheReportSaw()
    {
        var prepared = AssistReader.Prepared(Edited("assist-prepared.json", root =>
        {
            root["groups"]!["g3"]!["memoryFloorBytes"] = 2_147_483_648;
            root["groups"]!["g3"]!["cpuFloorCores"] = 1.5;
        }));
        var edit = AssistApply.Commands(Answer().Suggestions[2], prepared, 1)[0];
        Assert.Equal("""{"revision":1,"label":"Go tests","memoryFloorBytes":2147483648,"cpuFloorCores":1.5}""", edit.Input);
    }

    [Fact]
    public void ASuggestionOfWhatTheReportDidNotHoldIsRefusedWithTheMacsSentences()
    {
        var prepared = Prepared();
        void Refuses(string expected, string json)
        {
            var suggestion = Suggestion(json);
            Assert.Equal(expected, Assert.Throws<ClientException>(() => AssistApply.Effect(suggestion, prepared)).Message);
            Assert.Equal(expected, Assert.Throws<ClientException>(() => AssistApply.Commands(suggestion, prepared, 1)).Message);
            Assert.Null(AssistApply.Confirmation(suggestion, prepared));
        }
        Refuses(AssistWords.NoGroup, """{"kind":"merge","groups":["g1","g9"],"rationale":"r","title":"t"}""");
        Refuses(AssistWords.NoGroup, """{"kind":"merge","groups":["g1"],"rationale":"r","title":"t"}""");
        Refuses(AssistWords.NoGroup, """{"kind":"label","label":"x","rationale":"r","title":"t"}""");
        // w1 is a workload of g1, not of g2.
        Refuses(AssistWords.NoWorkload, """{"kind":"split","groups":["g2"],"workload":"w1","rationale":"r","title":"t"}""");
        Refuses(AssistWords.NoWorkload, """{"kind":"split","groups":["g1"],"workload":"w9","rationale":"r","title":"t"}""");
        Refuses(AssistWords.NoName, """{"kind":"label","groups":["g1"],"rationale":"r","title":"t"}""");
        Refuses(AssistWords.NoLimit, """{"kind":"limit","rationale":"r","title":"t"}""");
        Refuses(AssistWords.NoHeadroom, """{"kind":"headroom","rationale":"r","title":"t"}""");
        Refuses(AssistWords.NoPin, """{"kind":"pin","groups":["g1"],"feature":"script:build","rationale":"r","title":"t"}""");
        Refuses(AssistWords.NoPin, """{"kind":"pin","groups":["g1"],"feature":"script:build","pin":"required","rationale":"r","title":"t"}""");
        Refuses(AssistWords.NoPin, """{"kind":"pin","groups":["g1"],"pin":"ignored","rationale":"r","title":"t"}""");
    }

    [Fact]
    public void MergeAndSplitAskLearningsQuestionFirstAndTheOthersDoNot()
    {
        var prepared = Prepared();
        var suggestions = Answer().Suggestions;
        Assert.Equal(("Share learning?",
            "Move ‘label-LABELSECRET’'s job families into ‘go test ./... AWS_SECRET_ACCESS_KEY=ENVSECRET’. Their future predictions will share conservative learning. Commands and exact-variant success counts stay independent.",
            "Share learning"), AssistApply.Confirmation(suggestions[0], prepared));
        Assert.Equal(("Ungroup this workload?",
            "Move ‘pnpm build --password hunter2’ to its own group with all of its variants and measurements. It will stay excluded from automatic grouping. Active jobs continue.",
            "Ungroup workload"), AssistApply.Confirmation(suggestions[1], prepared));
        foreach (var suggestion in suggestions.Skip(2)) Assert.Null(AssistApply.Confirmation(suggestion, prepared));
    }

    // A change's answer is the group after it, read by the Learning page's own strict model: one that model refuses has no revision to take.
    [Theory]
    [InlineData("learning-detail.json", 3)]
    [InlineData("learning-significance.json", 4)]
    public void TheRevisionOfALearningAnswerIsTakenFromTheGroupGoAnswers(string fixture, int expected) => Assert.Equal(expected, AssistApply.Revision(Repository.Fixture(fixture)));

    [Theory]
    [InlineData("""{"revision":3}""")]
    [InlineData("""{"revision":3,"members":[]}""")]
    [InlineData("""{"message":"x"}""")]
    [InlineData("[3]")]
    [InlineData("not json")]
    [InlineData("")]
    public void AnAnswerThatIsNotAGroupHasNoRevision(string answer) => Assert.Null(AssistApply.Revision(answer));

    [Theory]
    [InlineData("""3.5""")]
    [InlineData("\"3\"")]
    [InlineData("""99999999999""")]
    [InlineData("""null""")]
    public void AGroupWithARevisionThatIsNoIntegerHasNoRevision(string revision)
    {
        var answer = System.Text.Json.Nodes.JsonNode.Parse(Repository.Fixture("learning-detail.json"))!.AsObject();
        answer["revision"] = System.Text.Json.Nodes.JsonNode.Parse(revision);
        Assert.Null(AssistApply.Revision(answer.ToJsonString()));
    }

    // ---- Words -----------------------------------------------------------------------------------------------------------------------------

    [Fact]
    public void TheWordsAreTheMacs()
    {
        Assert.Equal("Ask agent", AssistWords.Title);
        Assert.Equal("Your harness reads this report and suggests changes. Nothing changes until you apply a suggestion.", AssistWords.Intro);
        Assert.Equal("This is a custom command. It runs with your account's permissions and could change files.", AssistWords.Custom);
        Assert.Equal("Projects, groups and workloads are sent as project-1, group-3 and workload-7. Arguments, paths and environment are never sent.", AssistWords.NamesHidden);
        Assert.Equal("Waiting for Claude Code…", AssistWords.Waiting("Claude Code"));
        Assert.Equal("Apply suggestion 2: Limit 3 → 2", AssistWords.ApplyName(1, "Limit 3 → 2"));
        Assert.Equal("The harness failed (status 3).\nboom", AssistWords.Failed(3, "boom"));
        Assert.Equal("The harness failed (status 3).", AssistWords.Failed(3, ""));
        Assert.Equal("The harness did not answer within 5 minutes and was stopped.", AssistWords.TimedOut(TimeSpan.FromMinutes(5)));
    }

    [Theory]
    [InlineData(0, "0 bytes")]
    [InlineData(999, "999 bytes")]
    [InlineData(12_345, "12.3 KB")]
    [InlineData(1_500_000, "1.5 MB")]
    public void ASizeIsSaidAsFileExplorerSaysIt(long bytes, string expected) => Assert.Equal(expected, AssistWords.Size(bytes, System.Globalization.CultureInfo.InvariantCulture));

    // ---- The command line and the environment ------------------------------------------------------------------------------------------

    [Fact]
    public void TheCommandLineIsWhatTheSheetShows()
    {
        Assert.Equal(@"""C:\Program Files\claude.exe"" -p --tools """" --output-format text", AssistCommandLine.Line([@"C:\Program Files\claude.exe", "-p", "--tools", "", "--output-format", "text"]));
        Assert.Equal("plain", AssistCommandLine.Quote("plain"));
        Assert.Equal("\"a b\"", AssistCommandLine.Quote("a b"));
        Assert.Equal("\"\"", AssistCommandLine.Quote(""));
        Assert.Equal("\"a\\\"b\"", AssistCommandLine.Quote("a\"b"));
        // Backslashes are literal until a quote follows them: before the closing quote and before a quote they are doubled.
        Assert.Equal("C:\\dir\\file", AssistCommandLine.Quote("C:\\dir\\file"));
        Assert.Equal("\"a b\\\\\"", AssistCommandLine.Quote("a b\\"));
        Assert.Equal("\"a\\\\\\\\\\\"b\"", AssistCommandLine.Quote("a\\\\\"b"));
        // A shell's syntax is only text on a command line nothing but the program reads.
        Assert.Equal("\"& whoami\"", AssistCommandLine.Quote("& whoami"));
        Assert.Equal("a&b", AssistCommandLine.Quote("a&b"));
    }

    [Fact]
    public void TheEnvironmentIsTheAllowlistAndNothingElse()
    {
        var source = new Dictionary<string, string?>(StringComparer.OrdinalIgnoreCase)
        {
            ["SystemRoot"] = @"C:\Windows", ["USERPROFILE"] = @"C:\Users\queue-account", ["USERNAME"] = "queue-account", ["TEMP"] = @"C:\Users\queue-account\AppData\Local\Temp",
            ["TMP"] = @"C:\Users\queue-account\AppData\Local\Temp", ["APPDATA"] = @"C:\Users\queue-account\AppData\Roaming", ["LOCALAPPDATA"] = @"C:\Users\queue-account\AppData\Local",
            ["LANG"] = "", ["PATH"] = @"C:\Program Files\Git\cmd;C:\apps", ["HOME"] = @"C:\Users\queue-account", ["AWS_SECRET_ACCESS_KEY"] = "secret", ["GITHUB_TOKEN"] = "token",
            ["HTTPS_PROXY"] = "http://proxy", ["ANTHROPIC_API_KEY"] = "key", ["ComSpec"] = @"C:\Windows\System32\cmd.exe",
        };
        var environment = AssistEnvironment.Build(name => source.GetValueOrDefault(name), @"C:\Users\queue-account\.local\bin\claude.exe");
        Assert.Equal(["APPDATA", "LOCALAPPDATA", "PATH", "SystemRoot", "TEMP", "TMP", "USERNAME", "USERPROFILE"], environment.Keys);
        // The harness's own directory first, so a launcher finds its interpreter beside it, then Windows' own.
        Assert.Equal(@"C:\Users\queue-account\.local\bin;C:\Windows\System32;C:\Windows", environment["PATH"]);
        Assert.DoesNotContain("Git", environment["PATH"], StringComparison.Ordinal);
        Assert.Equal(@"C:\Windows", environment["SystemRoot"]);
    }

    [Fact]
    public void TheEnvironmentNeedsWindowsToSayWhereItIsAndKeepsTheRootOfADriveARoot()
    {
        Assert.Throws<ClientException>(() => AssistEnvironment.Build(_ => null, @"C:\claude.exe"));
        var environment = AssistEnvironment.Build(name => name == "SystemRoot" ? @"D:\Windows\" : null, @"C:\claude.exe");
        Assert.Equal(@"C:\;D:\Windows\System32;D:\Windows", environment["PATH"]);
        Assert.Equal(["PATH", "SystemRoot"], environment.Keys);
    }

    [Fact]
    public void TheReadersSentenceNamesWhatItFound()
    {
        // The strict reader's own message names what it found, and the sheet shows it as it is.
        var error = Assert.Throws<ContractException>(() => AssistReader.Result("""{"version":1,"summary":"","suggestions":[{"kind":"wipe","rationale":"r","title":"t"}]}"""));
        Assert.Contains("wipe", error.Message, StringComparison.Ordinal);
        Assert.IsType<JsonException>(error.InnerException);
    }

    // ---- A job found empty -----------------------------------------------------------------------------------------------------------

    [Fact]
    public void AJobIsEmptyWhenItsCountSaysSoWhetherOrNotItsMessageComes()
    {
        var looks = 0;
        var woken = 0;
        // The last process ends on the third look and the port says nothing at all: the wait still ends, true.
        Assert.True(JobEmpty.Wait(() => ++looks >= 3 ? 0 : 1, _ => { woken++; return false; }, TimeSpan.FromMinutes(5), TimeSpan.FromMilliseconds(250)));
        Assert.Equal(3, looks);
        Assert.Equal(2, woken);
        // Already empty: no wait for a message.
        Assert.True(JobEmpty.Wait(() => 0, _ => throw new InvalidOperationException("waited"), TimeSpan.FromMinutes(5), TimeSpan.FromMilliseconds(250)));
    }

    [Fact]
    public void AJobThatIsNeverEmptyIsNotFoundEmptyWhateverItsPortSays()
    {
        // Messages that arrive (true) do not make a job with a process in it empty; only the count does, and the limit ends the wait, false.
        Assert.False(JobEmpty.Wait(() => 1, _ => true, TimeSpan.FromMilliseconds(30), TimeSpan.FromMilliseconds(5)));
    }

    // ---- The layouts the Win32 calls are made with --------------------------------------------------------------------------------------

    // Each structure is the size and has the members at the offsets Windows documents, for 64 bits (the app's only platform). A member of a different size in the middle of one
    // moves every member after it, which compiles and runs and reads the wrong number.
    [Fact]
    public void EveryStructureHasTheLayoutWindowsDocuments()
    {
        if (IntPtr.Size != 8) return;
        static int Offset<T>(string member) => (int)Marshal.OffsetOf<T>(member);
        Assert.Equal(24, Marshal.SizeOf<AssistNative.SecurityAttributes>());
        Assert.Equal(8, Offset<AssistNative.SecurityAttributes>("SecurityDescriptor"));
        Assert.Equal(104, Marshal.SizeOf<AssistNative.StartupInfo>());
        Assert.Equal(60, Offset<AssistNative.StartupInfo>("Flags"));
        Assert.Equal(80, Offset<AssistNative.StartupInfo>("StdInput"));
        Assert.Equal(112, Marshal.SizeOf<AssistNative.StartupInfoEx>());
        Assert.Equal(104, Offset<AssistNative.StartupInfoEx>("AttributeList"));
        Assert.Equal(24, Marshal.SizeOf<AssistNative.ProcessInformation>());
        Assert.Equal(16, Offset<AssistNative.ProcessInformation>("ProcessId"));
        Assert.Equal(64, Marshal.SizeOf<AssistNative.BasicLimit>());
        Assert.Equal(16, Offset<AssistNative.BasicLimit>("LimitFlags"));
        Assert.Equal(144, Marshal.SizeOf<AssistNative.ExtendedLimit>());
        Assert.Equal(48, Marshal.SizeOf<AssistNative.BasicAccounting>());
        Assert.Equal(40, Offset<AssistNative.BasicAccounting>("ActiveProcesses"));
        Assert.Equal(16, Marshal.SizeOf<AssistNative.CompletionPort>());
    }
}
