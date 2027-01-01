using AgentQueue.Core.Cli;
using AgentQueue.Core.Contract;
using AgentQueue.Core.Shell;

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

    /// <summary>
    /// <c>agent-remote status|enable|disable|configure</c>: Go's phone-access status after the command. The Phone access page reads it when it opens and on Refresh (with
    /// Windows Firewall looked at again) and while it is on screen; the Permissions page reads it when it opens.
    /// </summary>
    Task<RemoteStatus> RunRemoteAsync(QueueCommand command, CancellationToken cancellation);

    /// <summary>What Windows says about this app's notifications, which the Permissions page asks when it opens. It reads a setting and never raises one.</summary>
    NotificationAnswer ReadNotifications();

    /// <summary>The latest 64 KB of a job's output, for the inspector.</summary>
    Task<string> ReadLogAsync(string path, CancellationToken cancellation);

    /// <summary>Open a file, show it in Explorer and copy text, which the fixture backends record instead of doing.</summary>
    IDesktop Desktop { get; }

    /// <summary>Ask agent's controller, harness and decoding of an answer, which a recorded queue answers from Go's recorded answers and runs no harness.</summary>
    IAssistBackend Assist { get; }

    /// <summary>Learning's groups and a group, which a recorded queue answers from Go's recorded answers.</summary>
    ILearningBackend Learning { get; }
}

internal sealed class CliBackend(QueueClient client) : IQueueBackend
{
    public Task<(Snapshot Snapshot, string Raw)> ReadStatusAsync(CancellationToken cancellation) => client.StatusAsync(cancellation);
    public Task<string> ChangeAsync(QueueCommand command, CancellationToken cancellation) => client.ChangeAsync(command, cancellation);
    public Task<Advice> ReadAdviceAsync(CancellationToken cancellation) => client.AdviceAsync(cancellation);
    public Task<ResourceSettings> ReadSettingsAsync(CancellationToken cancellation) => client.SettingsAsync(cancellation);
    public Task<AgentIntegration> ReadAgentsAsync(CancellationToken cancellation) => client.AgentsAsync(QueueCommand.AgentsStatus, cancellation);
    public Task<AgentIntegration> ChangeAgentAsync(string action, string runner, CancellationToken cancellation) => client.AgentsAsync(QueueCommand.Agents(action, runner), cancellation);
    public Task<RemoteStatus> RunRemoteAsync(QueueCommand command, CancellationToken cancellation) => client.RemoteAsync(command, cancellation);
    public NotificationAnswer ReadNotifications() => WindowsNotifications.Read();
    public Task<string> ReadLogAsync(string path, CancellationToken cancellation) => LogTail.ReadAsync(path, cancellation);
    public IDesktop Desktop { get; } = new ShellDesktop();
    public IAssistBackend Assist { get; } = new AssistBackend(client, new WindowsAssistHarness());
    public ILearningBackend Learning { get; } = new LearningBackend(client);
}

/// <summary>
/// A recorded status for the screenshots and the launch check. A change it accepts is applied to the recorded status, as
/// the daemon would: Run next moves the job to the front of its lane, so the real change path can be exercised end to end.
/// </summary>
internal sealed class FixtureBackend(string path, string? advicePath = null, string? settingsPath = null, string? agentsPath = null, string? agentsRefusal = null, string? phonePath = null, Func<NotificationAnswer>? notificationReader = null, string? assistPath = null, string? assistAnswerPath = null, string? learningCatalogPath = null, string? learningDetailPath = null) : IQueueBackend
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

    // Phone access: the recorded answers are Go's own (remote-status-*-windows.json and remote-failure-*.json, written by TestStatusContractGoldenWindows). The recorded
    // controller answers as Go does: configure saves a password (access stays as it was), enable turns it on, disable turns it off, and each answer is the
    // recorded status for that state, read from beside the one the run started from.
    private string? phoneState;

    /// <summary>The commands the page sent to <c>agent-remote</c>, exactly as the controller would have received them (arguments and standard input).</summary>
    public List<QueueCommand> Remote { get; } = [];

    /// <summary>How many times the status was read, which the launch check uses to prove when the Phone access and Permissions pages read it.</summary>
    public int RemoteReads { get; private set; }

    /// <summary>How many of those reads asked Go to look at Windows Firewall again.</summary>
    public int RemoteChecks { get; private set; }

    /// <summary>Whether the next status read fails, which the launch check uses to prove the page says so.</summary>
    public bool FailNextRemote { get; set; }

    /// <summary>Whether the next enable is refused as a declined administrator prompt, and whether the next configure is refused as a password Go will not take.</summary>
    public bool DeclineNextEnable { get; set; }
    public bool RefuseNextPassword { get; set; }

    /// <summary>A change to <c>agent-remote</c> that has not answered yet, which the launch check holds open to prove what the page does meanwhile.</summary>
    public TaskCompletionSource? HoldRemoteChange { get; set; }

    /// <summary>The recorded status the next read answers with (off, saved, ready, attention, public, blocked or unchecked); a run starts from the file it was given.</summary>
    public string? PhoneState => phoneState;

    public void ShowPhoneState(string state) => phoneState = state;

    private RemoteStatus RecordedRemote()
    {
        if (phonePath is null) throw new ClientException("The recorded queue has no phone access.");
        const string prefix = "remote-status-", suffix = "-windows.json";
        var name = Path.GetFileName(phonePath);
        phoneState ??= name.StartsWith(prefix, StringComparison.Ordinal) && name.EndsWith(suffix, StringComparison.Ordinal) && name.Length > prefix.Length + suffix.Length
            ? name[prefix.Length..^suffix.Length]
            : throw new ClientException($"{name} is not a recorded phone access status.");
        return RemoteStatus.Parse(File.ReadAllText(Path.Combine(Path.GetDirectoryName(phonePath)!, $"remote-status-{phoneState}-windows.json")));
    }

    private ClientException Recorded(string failure)
    {
        var document = StrictJson.Parse<ControllerFailure>(File.ReadAllText(Path.Combine(Path.GetDirectoryName(phonePath!)!, $"remote-failure-{failure}.json")), "failure fixture");
        return new ClientException(document.Error) { AboutPassword = document.Kind == "password" };
    }

    public async Task<RemoteStatus> RunRemoteAsync(QueueCommand command, CancellationToken cancellation)
    {
        var current = RecordedRemote();
        Remote.Add(command);
#if TEST_HOOKS
        TestJournal.Write("sent " + string.Join(' ', command.Arguments) + (command.Input is null ? "" : " <stdin>"));
#endif
        if (command.Arguments[0] == "status")
        {
            RemoteReads++;
            if (command.Arguments.Contains("--check-firewall")) RemoteChecks++;
            if (FailNextRemote)
            {
                FailNextRemote = false;
                throw new ClientException("The recorded queue did not answer the phone access.");
            }
            return current;
        }
        if (HoldRemoteChange is { } held) await held.Task.ConfigureAwait(false);
        switch (command.Arguments[0])
        {
            case "configure":
                if (RefuseNextPassword)
                {
                    RefuseNextPassword = false;
                    throw Recorded("password");
                }
                // A password saved while access is off leaves it off, as Go does; while it is on, it stays on.
                if (phoneState == "off") phoneState = "saved";
                break;
            case "enable":
                if (!current.Configured) throw new ClientException("Configure a password before enabling remote access");
                if (DeclineNextEnable)
                {
                    DeclineNextEnable = false;
                    throw Recorded("declined");
                }
                phoneState = "ready";
                break;
            case "disable":
                phoneState = phoneState == "off" ? "off" : "saved";
                break;
            default:
                throw new ClientException($"The recorded queue does not know agent-remote {command.Arguments[0]}.");
        }
        return RecordedRemote();
    }

    public NotificationAnswer ReadNotifications() => notificationReader?.Invoke() ?? NotificationAnswer.Unknown;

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

    /// <summary>Ask agent over Go's recorded report and answer; with no recorded report it has none to give.</summary>
    public RecordedAssist RecordedAssist { get; } = new(assistPath, assistAnswerPath);

    public IAssistBackend Assist => RecordedAssist;

    /// <summary>Learning over Go's recorded catalog and group; with no recorded answers it has none to give.</summary>
    public RecordedLearning? RecordedLearning { get; } = learningCatalogPath is not null && learningDetailPath is not null ? new RecordedLearning(learningCatalogPath, learningDetailPath) : null;

    public ILearningBackend Learning => RecordedLearning is { } recorded ? recorded : new NoLearning();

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
        if (command.Arguments.Count > 3 && command.Arguments[0] is "next" or "last") return MoveSeveral(command.Arguments[0] == "next", [.. command.Arguments.Skip(1).SkipLast(1).Select(a => int.Parse(a, System.Globalization.CultureInfo.InvariantCulture))]);
        return "Showing a recorded queue. Nothing was changed.";
    }

    // Several jobs move as one block that keeps its order, or none does, and the sentence is Go's (policy.MovedAllFirst, MovedAllLast).
    private string MoveSeveral(bool toFront, int[] ids)
    {
        var jobs = state!["jobs"]!.AsArray();
        var waiting = jobs.Where(j => (string?)j!["list"] == "waiting").ToList();
        var block = waiting.Where(j => ids.Contains((int)j!["id"]!)).ToList();
        if (block.Count != ids.Length) throw new ClientException("A job in the selection no longer waits.");
        var at = jobs.IndexOf(waiting[0]);
        foreach (var node in block) jobs.Remove(node);
        if (!toFront) at += waiting.Count - block.Count;
        foreach (var node in block) jobs.Insert(at++, node);
        var order = jobs.Where(j => (string?)j!["list"] == "waiting").ToList();
        for (var i = 0; i < order.Count; i++)
        {
            order[i]!["queuePosition"] = i + 1;
            order[i]!["actions"]!["next"]!["visible"] = i > 0;
            order[i]!["actions"]!["last"]!["visible"] = i < order.Count - 1;
        }
        return $"{ids.Length} jobs moved to the {(toFront ? "front" : "end")} of their lanes.";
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
    /// <summary>A queue that answers every read with a failure at once, which the launch check uses to see what asks for a read before the helpers are ready.</summary>
    public bool Fails { get; init; }

    public async Task<(Snapshot Snapshot, string Raw)> ReadStatusAsync(CancellationToken cancellation)
    {
        if (Fails) throw new ClientException("The queue did not answer.");
        await Task.Delay(Timeout.Infinite, cancellation).ConfigureAwait(false);
        throw new InvalidOperationException("unreachable: the delay only ends by cancellation");
    }

    public Task<string> ChangeAsync(QueueCommand command, CancellationToken cancellation) => Task.FromResult("");

    public Task<Advice> ReadAdviceAsync(CancellationToken cancellation) => throw new ClientException("The queue has not answered yet.");

    public Task<ResourceSettings> ReadSettingsAsync(CancellationToken cancellation) => throw new ClientException("The queue has not answered yet.");

    public Task<AgentIntegration> ReadAgentsAsync(CancellationToken cancellation) => throw new ClientException("The queue has not answered yet.");

    public Task<AgentIntegration> ChangeAgentAsync(string action, string runner, CancellationToken cancellation) => throw new ClientException("The queue has not answered yet.");

    public Task<RemoteStatus> RunRemoteAsync(QueueCommand command, CancellationToken cancellation) => throw new ClientException("The queue has not answered yet.");

    public NotificationAnswer ReadNotifications() => NotificationAnswer.Unknown;

    public Task<string> ReadLogAsync(string path, CancellationToken cancellation) => Task.FromResult("");

    public IDesktop Desktop { get; } = new RecordingDesktop();

    public IAssistBackend Assist { get; } = new RecordedAssist(null, null);

    public ILearningBackend Learning { get; } = new NoLearning();
}
#endif

/// <summary>A recorded queue with no recorded groups: every read says so, and the page tells it.</summary>
internal sealed class NoLearning : ILearningBackend
{
    public Task<LearningCatalog> CatalogAsync(int offset, string query, LearningFilter filter, CancellationToken cancellation) => throw new ClientException("The recorded queue has no learned workloads.");

    public Task<LearningDetail> DetailAsync(string id, (string Query, int Offset)? members, CancellationToken cancellation) => throw new ClientException("The recorded queue has no learned workloads.");

    public Task<LearningDetail> ChangeAsync(LearningChange change, CancellationToken cancellation) => throw new ClientException(LearningWords.Recorded);
}
