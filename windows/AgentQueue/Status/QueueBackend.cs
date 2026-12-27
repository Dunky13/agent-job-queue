using AgentQueue.Core.Cli;
using AgentQueue.Core.Contract;

namespace AgentQueue.Status;

/// <summary>Where the pages read the queue and send accepted changes. The shell never reaches the daemon any other way.</summary>
internal interface IQueueBackend
{
    Task<(Snapshot Snapshot, string Raw)> ReadStatusAsync(CancellationToken cancellation);
    Task<string> ChangeAsync(QueueCommand command, CancellationToken cancellation);

    /// <summary>The queue-length advice, which the System page reads when it opens and on Refresh (not with every poll).</summary>
    Task<Advice> ReadAdviceAsync(CancellationToken cancellation);

    /// <summary>The headroom and the range Go accepts, which the Scheduling page reads when it opens and on Refresh (not with every poll).</summary>
    Task<ResourceSettings> ReadSettingsAsync(CancellationToken cancellation);

    /// <summary>Every coding agent Go manages and whether the queue's instructions are in its file, which the Agents page reads when it opens and on Refresh (not with every poll).</summary>
    Task<AgentIntegration> ReadAgentsAsync(CancellationToken cancellation);

    /// <summary>Installs or removes the queue's instructions for one agent (<c>install</c> or <c>remove</c>) and answers with the status after the change.</summary>
    Task<AgentIntegration> ChangeAgentAsync(string action, string runner, CancellationToken cancellation);

    /// <summary>The latest 64 KB of a job's output, for the inspector.</summary>
    Task<string> ReadLogAsync(string path, CancellationToken cancellation);

    /// <summary>Open a file, show it in Explorer and copy text, which the fixture backends record instead of doing.</summary>
    IDesktop Desktop { get; }
}

internal sealed class CliBackend(QueueClient client) : IQueueBackend
{
    public Task<(Snapshot Snapshot, string Raw)> ReadStatusAsync(CancellationToken cancellation) => client.StatusAsync(cancellation);
    public Task<string> ChangeAsync(QueueCommand command, CancellationToken cancellation) => client.ChangeAsync(command, cancellation);
    public Task<Advice> ReadAdviceAsync(CancellationToken cancellation) => client.AdviceAsync(cancellation);
    public Task<ResourceSettings> ReadSettingsAsync(CancellationToken cancellation) => client.SettingsAsync(cancellation);
    public Task<AgentIntegration> ReadAgentsAsync(CancellationToken cancellation) => client.AgentsAsync(QueueCommand.AgentsStatus, cancellation);
    public Task<AgentIntegration> ChangeAgentAsync(string action, string runner, CancellationToken cancellation) => client.AgentsAsync(QueueCommand.Agents(action, runner), cancellation);
    public Task<string> ReadLogAsync(string path, CancellationToken cancellation) => LogTail.ReadAsync(path, cancellation);
    public IDesktop Desktop { get; } = new ShellDesktop();
}

/// <summary>
/// A recorded status for the screenshots and the launch check. A change it accepts is applied to the recorded status, as
/// the daemon would: Run next moves the job to the front of its lane, so the real change path can be exercised end to end.
/// </summary>
internal sealed class FixtureBackend(string path, string? advicePath = null, string? settingsPath = null, string? agentsPath = null, string? agentsRefusal = null) : IQueueBackend
{
    private System.Text.Json.Nodes.JsonObject? state, settings, agents;

    /// <summary>How many times the agents were read, which the launch check uses to prove when the Agents page reads them.</summary>
    public int AgentReads { get; private set; }

    /// <summary>Whether the next read of the agents fails, which the launch check uses to prove the page says so.</summary>
    public bool FailNextAgents { get; set; }

    // The recorded agents are Go's own answer (agents-status-*.json, written by TestWindowsIntegrationContractGolden); without one the recorded queue has none to give.
    public Task<AgentIntegration> ReadAgentsAsync(CancellationToken cancellation)
    {
        AgentReads++;
        if (FailNextAgents)
        {
            FailNextAgents = false;
            throw new ClientException("The recorded queue did not answer the agents.");
        }
        return Task.FromResult(AgentIntegration.Parse(RecordedAgents().ToJsonString()));
    }

    private System.Text.Json.Nodes.JsonObject RecordedAgents()
    {
        // A controller that cannot answer, as Go's Windows command cannot yet: every read and change fails with its sentence, as the page is told it.
        if (agentsRefusal is not null) throw new ClientException(agentsRefusal);
        if (agentsPath is null) throw new ClientException("The recorded queue has no agents.");
        return agents ??= System.Text.Json.Nodes.JsonNode.Parse(File.ReadAllText(agentsPath))!.AsObject();
    }

    // A change is applied to the recorded answer as Go would answer it: an agent Go gave a reason for is refused with it, the others take the
    // section in or out. The page's own commands are recorded, exactly as the controller would have received them.
    public async Task<AgentIntegration> ChangeAgentAsync(string action, string runner, CancellationToken cancellation)
    {
        var command = QueueCommand.Agents(action, runner);
        var recorded = RecordedAgents();
        Changes.Add([.. command.Arguments]);
#if TEST_HOOKS
        TestJournal.Write("sent " + string.Join(' ', command.Arguments));
#endif
        if (HoldChange is { } held) await held.Task.ConfigureAwait(false);
        if (RefuseNextChange is { } refusal)
        {
            RefuseNextChange = null;
            throw new ClientException(refusal);
        }
        var row = recorded["runners"]!.AsArray().FirstOrDefault(r => (string?)r!["id"] == runner)
            ?? throw new ClientException("Agent integration: invalid --runner");
        if ((string?)row["error"] is { } reason) throw new ClientException("Agent integration: " + reason);
        row["configured"] = action == "install";
        return AgentIntegration.Parse(recorded.ToJsonString());
    }

    /// <summary>How many times the headroom was read, which the launch check uses to prove when the Scheduling page reads it.</summary>
    public int SettingsReads { get; private set; }

    /// <summary>Whether the next headroom read fails, which the launch check uses to prove the page says so.</summary>
    public bool FailNextSettings { get; set; }

    /// <summary>A sentence the next accepted change is refused with, as Go refuses one; the launch check proves the page tells it.</summary>
    public string? RefuseNextChange { get; set; }

    /// <summary>A change that has not answered yet, which the launch check holds open to prove what the page does meanwhile.</summary>
    public TaskCompletionSource? HoldChange { get; set; }

    /// <summary>The changes the page sent, as the controller would have received them.</summary>
    public List<string[]> Changes { get; } = [];

    // Go's own headroom file (learning-settings.json, written by TestLearningContractGolden); without one the recorded queue has none to give.
    /// <summary>A headroom read that has the answer from when it started but does not return it yet (one read; the launch check releases it after a save), to prove a late answer is dropped.</summary>
    public TaskCompletionSource? HoldSettings { get; set; }

    public async Task<ResourceSettings> ReadSettingsAsync(CancellationToken cancellation)
    {
        SettingsReads++;
        if (FailNextSettings)
        {
            FailNextSettings = false;
            throw new ClientException("The recorded queue did not answer the headroom.");
        }
        if (settingsPath is null) throw new ClientException("The recorded queue has no headroom settings.");
        settings ??= System.Text.Json.Nodes.JsonNode.Parse(File.ReadAllText(settingsPath))!.AsObject();
        var answer = settings.ToJsonString();
        if (HoldSettings is { } held)
        {
            HoldSettings = null;
            await held.Task.ConfigureAwait(false);
        }
        return ResourceSettings.Parse(answer);
    }

    /// <summary>How many times the advice was read, which the launch check uses to prove when the System page reads it.</summary>
    public int AdviceReads { get; private set; }

    /// <summary>Whether the next advice read fails, which the launch check uses to prove the page says so.</summary>
    public bool FailNextAdvice { get; set; }

    // The recorded advice is Go's own (learning-advice.json); without one the recorded queue has none to give, and says so.
    public Task<Advice> ReadAdviceAsync(CancellationToken cancellation)
    {
        AdviceReads++;
        if (FailNextAdvice)
        {
            FailNextAdvice = false;
            throw new ClientException("The recorded queue did not answer the advice.");
        }
        if (advicePath is null) throw new ClientException("The recorded queue has no advice.");
        return Task.FromResult(StrictJson.Parse<Advice>(File.ReadAllText(advicePath), "advice fixture"));
    }

    public IDesktop Desktop { get; } = new RecordingDesktop();

    /// <summary>A read of a log to hold open and a status read to fail, which the launch check uses to prove what happens meanwhile.</summary>
    public TaskCompletionSource<string>? HeldRead { get; set; }
    public bool FailNextStatus { get; set; }

#if TEST_HOOKS
    /// <summary>Replaces the recorded queue, as the daemon changing it would; the next read shows it.</summary>
    public void Replace(string json) => state = System.Text.Json.Nodes.JsonNode.Parse(json)!.AsObject();

    /// <summary>Replaces the recorded agents, as the person editing <c>runners.json</c> would; the next read shows them.</summary>
    public void ReplaceAgents(string json) => agents = System.Text.Json.Nodes.JsonNode.Parse(json)!.AsObject();

    /// <summary>The recorded agents as they stand, which the launch check edits.</summary>
    public string RecordedAgentsJson() => RecordedAgents().ToJsonString();
#endif

    // A recorded run has no log file; the Mac's fixture says the same.
    public Task<string> ReadLogAsync(string path, CancellationToken cancellation)
    {
        return HeldRead is { } held ? held.Task : Task.FromResult("Sample output. A fixture run reads no log file.");
    }

    public Task<(Snapshot Snapshot, string Raw)> ReadStatusAsync(CancellationToken cancellation)
    {
        if (FailNextStatus)
        {
            FailNextStatus = false;
            throw new ClientException("The recorded queue did not answer.");
        }
        state ??= System.Text.Json.Nodes.JsonNode.Parse(File.ReadAllText(path))!.AsObject();
        var raw = state.ToJsonString();
        return Task.FromResult((SnapshotParser.Parse(raw, "status fixture"), raw));
    }

    public async Task<string> ChangeAsync(QueueCommand command, CancellationToken cancellation)
    {
        await ReadStatusAsync(cancellation).ConfigureAwait(false);
        Changes.Add([.. command.Arguments]);
        if (HoldChange is { } held) await held.Task.ConfigureAwait(false);
        if (RefuseNextChange is { } refusal)
        {
            RefuseNextChange = null;
            throw new ClientException(refusal);
        }
        // A headroom the page saves is kept, and the answer is the one Go writes (learning-settings-saved-*.json, beside the headroom fixture).
        if (command.Arguments is ["settings", "set", var key, var percent, "--json"] && settings is not null && settingsPath is not null && int.TryParse(percent, out var value))
        {
            settings[key] = value;
            var answer = Path.Combine(Path.GetDirectoryName(settingsPath)!, key == "headroom.memory" ? "learning-settings-saved-memory.json" : "learning-settings-saved-cpu.json");
            return StrictJson.Parse<ActionResult>(File.ReadAllText(answer), "headroom answer").Message;
        }
        if (command.Arguments is ["next", var id, "--json"] && int.TryParse(id, out var jobId)) return MoveToFront(jobId);
        return "Showing a recorded queue. Nothing was changed.";
    }

    // The recorded jobs are in start order within their list; the first waiting job has no Run next, the others do.
    private string MoveToFront(int jobId)
    {
        var jobs = state!["jobs"]!.AsArray();
        var waiting = jobs.Where(j => (string?)j!["list"] == "waiting").ToList();
        var job = waiting.First(j => (int)j!["id"]! == jobId)!;
        var first = waiting[0]!;
        if (ReferenceEquals(job, first)) return "Job #" + jobId + " is already first.";
        var firstIndex = jobs.IndexOf(first);
        // The two swap their Run next states: the job now first has none to offer, and the one it passed gains it.
        (job["actions"]!["next"], first["actions"]!["next"]) = (first["actions"]!["next"]!.DeepClone(), job["actions"]!["next"]!.DeepClone());
        jobs.Remove(job);
        jobs.Insert(firstIndex, job);
        var position = 1;
        foreach (var node in jobs.Where(j => (string?)j!["list"] == "waiting")) node!["queuePosition"] = position++;
        return $"Job #{jobId} moved to the front of its lane.";
    }
}

#if TEST_HOOKS
/// <summary>A queue that has not answered yet, for the startup captures: the page shows "Connecting to queue".</summary>
internal sealed class PendingBackend : IQueueBackend
{
    public async Task<(Snapshot Snapshot, string Raw)> ReadStatusAsync(CancellationToken cancellation)
    {
        await Task.Delay(Timeout.Infinite, cancellation).ConfigureAwait(false);
        throw new InvalidOperationException("unreachable: the delay only ends by cancellation");
    }

    public Task<string> ChangeAsync(QueueCommand command, CancellationToken cancellation) => Task.FromResult("");

    public Task<Advice> ReadAdviceAsync(CancellationToken cancellation) => throw new ClientException("The queue has not answered yet.");

    public Task<ResourceSettings> ReadSettingsAsync(CancellationToken cancellation) => throw new ClientException("The queue has not answered yet.");

    public Task<AgentIntegration> ReadAgentsAsync(CancellationToken cancellation) => throw new ClientException("The queue has not answered yet.");

    public Task<AgentIntegration> ChangeAgentAsync(string action, string runner, CancellationToken cancellation) => throw new ClientException("The queue has not answered yet.");

    public Task<string> ReadLogAsync(string path, CancellationToken cancellation) => Task.FromResult("");

    public IDesktop Desktop { get; } = new RecordingDesktop();
}
#endif
