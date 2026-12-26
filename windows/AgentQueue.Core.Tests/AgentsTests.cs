using System.Text.Json;
using System.Text.Json.Nodes;
using AgentQueue.Core.Cli;
using AgentQueue.Core.Contract;
using AgentQueue.Core.Shell;

namespace AgentQueue.Core.Tests;

/// <summary>
/// The Agents page's words, contract, commands and state against the shared record (<c>native/tests/fixtures/ui-copy.json</c>, <c>agentsPage</c>) and
/// the answers Go writes (<c>agents-status-linux.json</c> and <c>agents-status-registry-error-linux.json</c>, pinned by <c>TestIntegrationContractGolden</c>).
/// Go's Windows integration is still a fail-closed stub, so these are the answers of the one platform that has a real one; the shape is the same on every
/// platform and the shell parses it the same way.
/// </summary>
public sealed class AgentsTests : IDisposable
{
    private readonly string directory = Directory.CreateTempSubdirectory("agent-queue-agents").FullName;

    public void Dispose() => Directory.Delete(directory, recursive: true);

    private static JsonElement Page()
    {
        using var copy = JsonDocument.Parse(Repository.Fixture("ui-copy.json"));
        return copy.RootElement.GetProperty("agentsPage").Clone();
    }

    private static AgentIntegration Recorded() => AgentIntegration.Parse(Repository.Fixture("agents-status-linux.json"));

    private static string Edited(Action<JsonObject> edit, string fixture = "agents-status-linux.json")
    {
        var root = JsonNode.Parse(Repository.Fixture(fixture))!.AsObject();
        edit(root);
        return root.ToJsonString();
    }

    [Fact]
    public void TheAgentsCopyIsTheSharedCopy()
    {
        var page = Page();
        Assert.Equal(AgentsWords.Title, page.GetProperty("title").GetString());
        Assert.Equal(AgentsWords.MacAccount, page.GetProperty("account").GetString());
        Assert.Equal(AgentsWords.Checking, page.GetProperty("checking").GetString());
        Assert.Equal(AgentsWords.Updating, page.GetProperty("updating").GetString());
        Assert.Equal(page.GetProperty("state").EnumerateArray().Select(s => s.GetString()), [AgentsWords.Installed, AgentsWords.NotInstalled]);
        Assert.Equal(AgentsWords.PathUnavailable, page.GetProperty("pathUnavailable").GetString());
        Assert.Equal(AgentsWords.Caption, page.GetProperty("caption").GetString());
        Assert.Equal(AgentsWords.Saved, page.GetProperty("saved").GetString());
        Assert.Equal(AgentsWords.Retry, page.GetProperty("retry").GetString());
        Assert.Equal(page.GetProperty("other").EnumerateArray().Select(s => s.GetString()), [AgentsWords.OtherTitle, AgentsWords.MacOther, AgentsWords.Disclosure]);
        Assert.Equal(AgentIntegration.Unexpected, page.GetProperty("unexpected").GetString());
        // The Mac's sentence names the registry file the shell replaces; it must still be in the sentence.
        Assert.Contains(AgentsWords.MacRegistry, AgentsWords.MacOther, StringComparison.Ordinal);
        // The Windows-only words (pending owner review) are pinned here, since the shared record does not hold them: the Copy button's name, and the
        // Queue page's form for a copy the desktop refused.
        Assert.Equal("Copy instructions", AgentsWords.CopyInstructions);
        Assert.Equal("Cannot copy the instructions: The clipboard is busy.", Words.Fill(AgentsWords.CopyFailed, "The clipboard is busy."));
    }

    [Fact]
    public void TheSubtitleNamesWindowsAndTheRegistryIsGosOwnFile()
    {
        Assert.Equal("For this Windows account", AgentsWords.Account());
        var recorded = Recorded();
        Assert.Equal("Copy the queue instructions into the harness's shared instructions, or list it in /srv/queue-account/.config/agent-heavy/runners.json to manage it here.", AgentsWords.OtherText(recorded.Registry));
        // With no file from Go the clause that names the Mac's file is left out: Windows never shows a Unix path.
        Assert.Equal("Copy the queue instructions into the harness's shared instructions.", AgentsWords.OtherText(null));
        Assert.Equal(AgentsWords.OtherText(null), AgentsWords.OtherText(""));
        Assert.DoesNotContain("~", AgentsWords.OtherText(null), StringComparison.Ordinal);
    }

    [Fact]
    public void GosAnswerIsParsedAsGoWroteIt()
    {
        var status = Recorded();
        Assert.Equal(["codex", "claude", "gemini"], status.Runners.Select(r => r.Id));
        Assert.Equal(["Codex", "Claude Code", "Gemini CLI"], status.Runners.Select(r => r.Name));
        Assert.Equal([true, false, false], status.Runners.Select(r => r.Configured));
        Assert.Null(status.Runners[0].Error);
        Assert.Equal("Instructions must not be group/world-writable", status.Runners[1].Error);
        Assert.StartsWith("## Agent Job Queue", status.Instruction, StringComparison.Ordinal);
        Assert.Equal("/srv/queue-account/.config/agent-heavy/runners.json", status.Registry);
    }

    [Fact]
    public void TheRegistryErrorRowIsAnAgentRowWithGosReason()
    {
        var status = AgentIntegration.Parse(Repository.Fixture("agents-status-registry-error-linux.json"));
        var row = status.Runners[^1];
        Assert.Equal((AgentIntegration.RegistryErrorId, "Runner registry", false), (row.Id, row.Name, row.Configured));
        Assert.StartsWith("runners.json entry \"Bad Id\"", row.Error, StringComparison.Ordinal);
        // It says "Not installed", as on the Mac, and Go's reason is read after the file.
        Assert.Equal("Not installed", AgentsWords.StateWord(row));
        Assert.Equal($"Not installed. {row.Path}", AgentsWords.Help(row));
    }

    [Fact]
    public void AnAgentIsDescribedByItsStateAndItsFile()
    {
        var status = Recorded();
        Assert.Equal("Installed. /srv/queue-account/.codex/AGENTS.md", AgentsWords.Help(status.Runners[0]));
        // Go's reason is the switch's status, so the help does not say it a second time.
        Assert.Equal("Not installed. /srv/queue-account/.claude/CLAUDE.md", AgentsWords.Help(status.Runners[1]));
        var withoutPath = new AgentRunner { Configured = false, Error = null, Id = "x", Name = "X", Path = null };
        Assert.Equal("Instruction path unavailable", AgentsWords.PathLine(withoutPath));
        Assert.Equal("Not installed. Instruction path unavailable", AgentsWords.Help(withoutPath));
    }

    [Fact]
    public void AnAnswerTheMacRefusesIsRefusedWithTheMacsSentence()
    {
        foreach (var edit in new Action<JsonObject>[]
        {
            root => root["runners"] = new JsonArray(),
            root => root["runners"]![0]!["id"] = "Codex",
            root => root["runners"]![0]!["id"] = "codex\n",
            root => root["runners"]![0]!["id"] = new string('a', 33),
            root => root["runners"]![0]!["id"] = "1codex",
            root => root["runners"]![1]!["id"] = "codex",
        })
        {
            var failure = Assert.Throws<ContractException>(() => AgentIntegration.Parse(Edited(edit)));
            Assert.Equal("Agent integration returned an unexpected runner list.", failure.Message);
        }
        // The longest id and the registry's own id are fine.
        Assert.Equal(2, AgentIntegration.Parse(Edited(root => { root["runners"]![0]!["id"] = "a" + new string('b', 31); root["runners"]![1]!["id"] = "runners.json"; })).Runners.Count(r => r.Id.Length is 32 or 12));
    }

    [Fact]
    public void AnAnswerThatIsNotTheContractIsRefusedInWords()
    {
        foreach (var edit in new Action<JsonObject>[]
        {
            root => root["extra"] = 1,
            root => root["runners"]![0]!.AsObject()["extra"] = true,
            root => root.Remove("registry"),
            root => root.Remove("instruction"),
            root => root["runners"]![0]!.AsObject().Remove("error"),
            root => root["runners"]![0]!["configured"] = "yes",
            root => root["runners"]![0]!["name"] = null,
            root => root["instruction"] = 7,
            // The deserializer does not apply nullable annotations to a list's elements: a null runner is refused at the boundary, not met later as a null object.
            root => root["runners"]![0] = null,
        })
            Assert.Throws<ContractException>(() => AgentIntegration.Parse(Edited(edit)));
        Assert.Throws<ContractException>(() => AgentIntegration.Parse("not json"));
        Assert.Throws<ContractException>(() => AgentIntegration.Parse(Repository.Fixture("agents-status-linux.json") + " {}"));
    }

    private sealed class FakeRunner(ProcessResult result) : IProcessRunner
    {
        public IReadOnlyList<string> Arguments { get; private set; } = [];
        public TimeSpan Timeout { get; private set; }

        public Task<ProcessResult> RunAsync(string executable, IReadOnlyList<string> arguments, string? input, TimeSpan timeout, CancellationToken cancellation)
        {
            Arguments = arguments;
            Timeout = timeout;
            return Task.FromResult(result);
        }
    }

    private QueueClient Client(ProcessResult result, out FakeRunner runner)
    {
        File.WriteAllText(Path.Combine(directory, "agent-heavy.exe"), "");
        runner = new FakeRunner(result);
        return new QueueClient(directory, runner);
    }

    [Fact]
    public async Task TheCommandsAreTheMacsArgumentsWithTheMacsDeadline()
    {
        var client = Client(new ProcessResult(0, Repository.Fixture("agents-status-linux.json")), out var runner);
        var status = await client.AgentsAsync(QueueCommand.AgentsStatus);
        Assert.Equal(["agents", "status", "--json"], runner.Arguments);
        Assert.Equal(TimeSpan.FromSeconds(25), runner.Timeout);
        Assert.Equal(3, status.Runners.Count);
        Assert.Equal(Controller.Heavy, QueueCommand.AgentsStatus.Controller);
        await client.AgentsAsync(QueueCommand.Agents("install", "claude"));
        Assert.Equal(["agents", "install", "--runner", "claude", "--json"], runner.Arguments);
        await client.AgentsAsync(QueueCommand.Agents("remove", "codex"));
        Assert.Equal(["agents", "remove", "--runner", "codex", "--json"], runner.Arguments);
        Assert.Equal(TimeSpan.FromSeconds(25), runner.Timeout);
    }

    [Fact]
    public async Task GosRefusalIsTheMessageAndAnAnswerOffTheContractIsAContractError()
    {
        var client = Client(new ProcessResult(1, "Agent integration: Instructions must not be group/world-writable\n"), out _);
        var failure = await Assert.ThrowsAsync<ClientException>(() => client.AgentsAsync(QueueCommand.Agents("install", "claude")));
        Assert.Equal("Agent integration: Instructions must not be group/world-writable", failure.Message);
        client = Client(new ProcessResult(0, "{\"runners\": []}"), out _);
        await Assert.ThrowsAsync<ContractException>(() => client.AgentsAsync(QueueCommand.AgentsStatus));
    }

    private static readonly string[] Ids = ["codex", "claude", "gemini"];

    private static AgentsSession Opened()
    {
        var session = new AgentsSession();
        Assert.True(session.BeginRead());
        session.Read(Recorded());
        return session;
    }

    [Fact]
    public void ASwitchShowsWhatIsInstalledAndTheRequestWhileGoWorks()
    {
        var session = Opened();
        Assert.Equal([true, false, false], Ids.Select(session.Shown));
        Assert.Equal(AgentsAsk.Send, session.Ask("gemini", true));
        Assert.Equal(AgentsBusy.Changing, session.Busy);
        Assert.True(session.Shown("gemini"));
        // The request shows on its own switch only, and a Refresh meanwhile is dropped, so it cannot snap the switch back.
        Assert.False(session.Shown("claude"));
        Assert.False(session.BeginRead());
        Assert.True(session.Shown("gemini"));
        var after = AgentIntegration.Parse(Edited(root => root["runners"]![2]!["configured"] = true));
        session.Changed(after);
        Assert.Equal((AgentsBusy.No, null, true), (session.Busy, session.Pending, session.Shown("gemini")));
        Assert.Equal((AgentsWords.Saved, 1), (session.Notice, session.NoticeEvent));
        Assert.Null(session.Error);
    }

    [Fact]
    public void AChangeIsOneAtATimeAndARepeatedNotificationIsNotAChange()
    {
        var session = Opened();
        Assert.Equal(AgentsAsk.Send, session.Ask("gemini", true));
        // The same position again (a notification the switch raised twice) is nothing new: no second change, nothing said.
        Assert.Equal(AgentsAsk.Ignore, session.Ask("gemini", true));
        // Another position while Go works is refused in words, and the page puts the switch back.
        Assert.Equal(AgentsAsk.Refuse, session.Ask("claude", true));
        Assert.Equal(AgentsAsk.Refuse, session.Ask("codex", false));
        Assert.Equal(("gemini", true), session.Pending!.Value);
        // A read in flight refuses a change the same way.
        session.Changed(Recorded());
        Assert.True(session.BeginRead());
        Assert.Equal(AgentsAsk.Refuse, session.Ask("gemini", true));
    }

    [Fact]
    public void AnAgentWithAProblemCannotBeChangedAndAnUnknownOneIsPutBack()
    {
        var session = Opened();
        // Claude has Go's reason: its switch is off, and the Mac disables it.
        Assert.Equal(AgentsAsk.Revert, session.Ask("claude", true));
        Assert.Equal(AgentsAsk.Revert, session.Ask("nobody", true));
        Assert.Equal((AgentsBusy.No, null), (session.Busy, session.Pending));
        // Turning an installed agent off is a change.
        Assert.Equal(AgentsAsk.Send, session.Ask("codex", false));
        Assert.False(session.Shown("codex"));
    }

    [Fact]
    public void AFailedChangeIsToldInGosWordsTheFilesAreReadAgainAndTheSwitchesShowWhatIsInstalled()
    {
        var session = Opened();
        Assert.Equal(AgentsAsk.Send, session.Ask("gemini", true));
        var latest = Recorded();
        session.ChangeFailed("Agent integration: disk full", latest);
        Assert.Equal("Agent integration: disk full Refresh status before retrying; some changes may have been saved.", session.Error);
        Assert.Equal(("gemini", 1, null, AgentsBusy.No), (session.ErrorAbout, session.ErrorEvent, session.Notice, session.Busy));
        Assert.False(session.Shown("gemini"));
        Assert.Same(latest, session.Status);
        // The next change clears the failure and its mark.
        Assert.Equal(AgentsAsk.Send, session.Ask("gemini", true));
        Assert.Equal((null, null), (session.Error, session.ErrorAbout));
        // When the files could not be read again either, the status the page had stays.
        session.ChangeFailed("no", null);
        Assert.Same(latest, session.Status);
        Assert.Equal(2, session.ErrorEvent);
    }

    [Fact]
    public void AFailedReadKeepsTheStatusAndSaysWhyOnce()
    {
        var session = new AgentsSession();
        Assert.True(session.BeginRead());
        Assert.Null(session.Status);
        session.ReadFailed("The agent reader stopped unexpectedly.");
        Assert.Equal(("The agent reader stopped unexpectedly.", 1, null, AgentsBusy.No), (session.Error, session.ErrorEvent, session.ErrorAbout, session.Busy));
        Assert.True(session.BeginRead());
        var recorded = Recorded();
        session.Read(recorded);
        Assert.Equal((null, 1, recorded), (session.Error, session.ErrorEvent, session.Status));
        // A failed Refresh leaves the rows on screen.
        Assert.True(session.BeginRead());
        session.ReadFailed("again");
        Assert.Same(recorded, session.Status);
        Assert.Equal(2, session.ErrorEvent);
    }
}
