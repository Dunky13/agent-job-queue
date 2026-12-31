using System.Text.Json.Nodes;
using AgentQueue.Core.Cli;
using AgentQueue.Core.Contract;

namespace AgentQueue.Status;

/// <summary>
/// Ask agent for the screenshots and the launch check: the report is Go's own answer (<c>assist-prepared.json</c>, written by <c>TestAssistContractGolden</c> and never
/// edited), the harness "prints" Go's recorded answer (<c>assist-result.json</c>, a bare JSON object is a valid harness answer) and Go's decoding of it is that same
/// file. No process runs and no queue is changed. What the sheet sends is recorded exactly as the controller would have received it (arguments and standard input),
/// and a learning change is answered as Go answers one: with the revision after it, and refused as stale when the revision it carries is not the current one.
/// </summary>
internal sealed class RecordedAssist(string? preparedPath, string? answerPath) : IAssistBackend
{
    private int? revision;

    private string Prepared() => File.ReadAllText(preparedPath ?? throw new ClientException("The recorded queue has no assist report."));

    private string Answer() => File.ReadAllText(answerPath ?? throw new ClientException("The recorded queue has no assist answer."));

    /// <summary>Everything the sheet sent to the controller, in order.</summary>
    public List<QueueCommand> Commands { get; } = [];

    /// <summary>Each harness run the sheet started: the command and the text it was given.</summary>
    public List<AssistRun> Harnessed { get; } = [];

    /// <summary>How many answers the sheet had decoded.</summary>
    public int Parses { get; private set; }

    /// <summary>A harness that has not answered yet, which the launch check holds open to prove what the sheet does meanwhile (and that Stop ends it).</summary>
    public TaskCompletionSource? HoldHarness { get; set; }

    /// <summary>Set when the held harness was told to stop.</summary>
    public bool HarnessStopped { get; private set; }

    public Task<string> RunAsync(QueueCommand command, CancellationToken cancellation)
    {
        Commands.Add(command);
        switch (command.Arguments[0])
        {
            case "assist":
                return Task.FromResult(Prepared());
            case "profiles":
            {
                var current = revision ??= AssistReader.Prepared(Prepared()).Revision;
                var sent = command.Input is { } input ? (int?)JsonNode.Parse(input)?["revision"]?.GetValue<int>() : null;
                if (sent != current) throw new ClientException("Learning changed since you opened it; refresh before saving");
                revision = current + 1;
                // Go answers a change with the group after it, which the recorded one is at the revision the change made.
                var group = JsonNode.Parse(File.ReadAllText(Path.Combine(Path.GetDirectoryName(preparedPath!)!, "learning-detail.json")))!.AsObject();
                group["revision"] = revision;
                return Task.FromResult(group.ToJsonString());
            }
            default:
                return Task.FromResult("""{"message": "Done."}""");
        }
    }

    public async Task<string> RunHarnessAsync(AssistRun run, CancellationToken cancellation)
    {
        Harnessed.Add(run);
        if (HoldHarness is { } held)
        {
            try
            {
                await held.Task.WaitAsync(cancellation);
            }
            catch (OperationCanceledException)
            {
                HarnessStopped = true;
                throw;
            }
        }
        return Answer();
    }

    public Task<string> ParseAsync(string answer, CancellationToken cancellation)
    {
        Parses++;
        cancellation.ThrowIfCancellationRequested();
        return Task.FromResult(Answer());
    }
}
