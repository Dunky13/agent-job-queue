using System.Text;
using AgentQueue.Core.Cli;
using AgentQueue.Core.Contract;

namespace AgentQueue.Core.Shell;

public enum AssistPhase { Idle, Preparing, Running, Applying }

/// <summary>
/// What Ask agent holds and may do next, as the Mac's <c>AssistStore</c> does (<c>native/Assist/Assist.swift</c>) and with the lessons the Linux port's reviews
/// taught. Go decides the report, the exact text and command, and what an answer may hold (ADR 0007, ADR 0014): <see cref="IAssistBackend"/> asks it, this keeps
/// the answers and says what each button may do. Nothing is stored beyond the sheet's own life.
/// <list type="bullet">
/// <item>Nothing runs a harness but <see cref="SendAsync"/>, which the sheet calls from the person's Send, and only with the report as Go prepared it.</item>
/// <item>A stale answer is never shown. Every run takes a generation; a Stop, a new report, a close or a Quit changes it, and what a run produces under an older
/// one is dropped, however late it arrives. That includes the answer of a harness that finished just as Stop was pressed.</item>
/// <item>Apply is one suggestion, once, through the operations the app already calls. The learning revision the sheet sends advances only when Go's answer shows
/// exactly the sheet's own change (revision plus one), so a change made elsewhere makes the next learning suggestion refuse as stale.</item>
/// </list>
/// </summary>
public sealed class AssistSession(IAssistBackend backend)
{
    private readonly object gate = new();
    private readonly Dictionary<int, string> outcomes = [];
    // The run in flight is ended through these two, and not through a field of its own type, so the session is not an owner of something to dispose: a source that never
    // had a timer or a linked token holds nothing but a flag, and is let go of when the next run replaces it.
    private Action? cancelCurrent;
    private Action? releaseCurrent;
    private Task? sending;
    private int generation;
    private int revision;

    /// <summary>Raised after any change of what the sheet shows. It may come from any thread; the sheet moves it onto its own.</summary>
    public event Action? Changed;

    public AssistPhase Phase { get; private set; }
    public AssistPrepared? Prepared { get; private set; }
    public bool IncludeNames { get; private set; }
    public AssistResult? Result { get; private set; }
    public string? Error { get; private set; }

    /// <summary>The start of an answer that failed validation, shown as plain text.</summary>
    public string? RawOutput { get; private set; }

    /// <summary>The learning revision the next learning change is sent with.</summary>
    public int Revision { get { lock (gate) return revision; } }

    public string RunnerName => Prepared?.RunnerName ?? "the harness";

    /// <summary>What each suggestion's Apply did, by its place in the answer.</summary>
    public IReadOnlyDictionary<int, string> Outcomes { get { lock (gate) return new Dictionary<int, string>(outcomes); } }

    public bool IsApplied(int index) { lock (gate) return outcomes.TryGetValue(index, out var outcome) && outcome == AssistWords.Applied; }

    public Task OpenAsync() => PrepareAsync(Prepared?.Runner);

    public Task SetIncludeNamesAsync(bool value)
    {
        lock (gate) IncludeNames = value;
        return PrepareAsync(Prepared?.Runner);
    }

    /// <summary>Asks Go for the report, the exact text and the command (for <paramref name="runner"/>, or Go's first), and drops what an earlier report showed.</summary>
    public async Task PrepareAsync(string? runner)
    {
        var (token, mine) = Begin(AssistPhase.Preparing);
        Changed?.Invoke();
        bool names;
        lock (gate) names = IncludeNames;
        try
        {
            var prepared = AssistReader.Prepared(await backend.RunAsync(QueueCommand.AssistPrepare(runner, names), token));
            Publish(mine, () =>
            {
                Prepared = prepared;
                ClearAnswer();
                Phase = AssistPhase.Idle;
            });
        }
        catch (OperationCanceledException)
        {
            // A later run, a Stop or a close took over, and set what the sheet shows.
        }
        catch (Exception error) when (error is ClientException or ContractException)
        {
            Publish(mine, () =>
            {
                Prepared = null;
                ClearAnswer();
                Error = error.Message;
                Phase = AssistPhase.Idle;
            });
        }
    }

    /// <summary>
    /// Runs the harness with exactly the shown text and command, then has Go decode its answer. Nothing is sent before this, and this is called only from Send.
    /// The task ends when the harness's processes are gone and its private directory is removed.
    /// </summary>
    public Task SendAsync()
    {
        var task = SendCoreAsync();
        lock (gate) sending = task;
        return task;
    }

    private async Task SendCoreAsync()
    {
        AssistPrepared prepared;
        CancellationToken token;
        int mine;
        lock (gate)
        {
            if (Phase != AssistPhase.Idle || Prepared is not { } known) return;
            prepared = known;
            ClearAnswer();
            (token, mine) = Begin(AssistPhase.Running);
        }
        Changed?.Invoke();

        string output;
        try
        {
            output = await backend.RunHarnessAsync(new AssistRun(prepared.Command, prepared.Prompt), token);
        }
        catch (OperationCanceledException)
        {
            return;
        }
        catch (Exception error) when (error is ClientException or System.ComponentModel.Win32Exception or IOException or UnauthorizedAccessException)
        {
            // The runner's contract is a ClientException with the sentence to show; anything else the system says is shown the same way and never reaches the app's last-resort
            // handler, which ends the app.
            var sentence = error is ClientException ? error.Message : AssistWords.NotStarted(error.Message);
            Publish(mine, () =>
            {
                Error = sentence;
                Phase = AssistPhase.Idle;
            });
            return;
        }

        // The answer of a harness that finished as Stop was pressed is dropped before Go is asked about it, and again where it would be shown.
        if (!Current(mine)) return;
        try
        {
            var decoded = AssistReader.Result(await backend.ParseAsync(output, token));
            Publish(mine, () =>
            {
                Result = decoded;
                revision = prepared.Revision;
                Phase = AssistPhase.Idle;
            });
        }
        catch (OperationCanceledException)
        {
            // Stopped while Go decoded it: its result is never shown.
        }
        catch (Exception error) when (error is ClientException or ContractException or IOException or UnauthorizedAccessException)
        {
            Publish(mine, () =>
            {
                Error = AssistWords.NotValid + " " + error.Message;
                RawOutput = Excerpt(output);
                Phase = AssistPhase.Idle;
            });
        }
    }

    // The first 2 KiB of what the harness printed, as plain text.
    private static string Excerpt(string output)
    {
        var bytes = Encoding.UTF8.GetBytes(output);
        var length = Math.Min(2_048, bytes.Length);
        // Not in the middle of a character: a cut that lands on a continuation byte goes back to the character's first byte and leaves that character out.
        if (length < bytes.Length)
        {
            while (length > 0 && (bytes[length] & 0xC0) == 0x80) length--;
        }
        return Encoding.UTF8.GetString(bytes, 0, length);
    }

    /// <summary>
    /// Stops a running harness (its whole process tree is ended) and drops its answer, even one already on its way. The sheet stays as it was before Send and
    /// shows nothing for it: stopping is not a failure.
    /// </summary>
    public void Stop()
    {
        lock (gate)
        {
            if (Phase is not (AssistPhase.Preparing or AssistPhase.Running)) return;
            Abandon();
        }
        Changed?.Invoke();
    }

    /// <summary>The sheet closes: a running harness is stopped and nothing of this report or its answer is kept.</summary>
    public void Close()
    {
        lock (gate)
        {
            Abandon();
            Prepared = null;
            ClearAnswer();
            // Include names is off each time the dialog opens, as it is when the app starts: names are sent only when the person turns them on for this report.
            IncludeNames = false;
        }
        Changed?.Invoke();
    }

    /// <summary>
    /// The app is quitting: the same as <see cref="Close"/>, and the wait for the harness's processes to be gone and its directory removed, which a
    /// stuck process cannot make longer than a quarter of a minute (the Job Object ends the tree when this app ends in any case).
    /// </summary>
    public async Task QuitAsync()
    {
        Task? running;
        lock (gate) running = sending;
        Close();
        if (running is null) return;
        try
        {
            await running.WaitAsync(TimeSpan.FromSeconds(15));
        }
        catch (Exception error) when (error is TimeoutException or OperationCanceledException)
        {
            // Quitting goes on: its own end closes the job.
        }
    }

    /// <summary>Applies one suggestion through the operations the app already calls, once.</summary>
    public async Task ApplyAsync(int index)
    {
        AssistPrepared prepared;
        AssistSuggestion suggestion;
        int mine, at;
        lock (gate)
        {
            if (Phase != AssistPhase.Idle || Prepared is not { } known || Result is not { } answer || index < 0 || index >= answer.Suggestions.Count
                || (outcomes.TryGetValue(index, out var done) && done == AssistWords.Applied)) return;
            (prepared, suggestion, mine, at) = (known, answer.Suggestions[index], generation, revision);
            Phase = AssistPhase.Applying;
        }
        Changed?.Invoke();

        var outcome = AssistWords.Applied;
        var next = at;
        try
        {
            foreach (var command in AssistApply.Commands(suggestion, prepared, at))
            {
                // Not cancellable: an accepted change is not undone by closing the sheet.
                var reply = await backend.RunAsync(command, CancellationToken.None);
                // Each learning change adds one revision. Any other step means learning changed elsewhere, so later suggestions keep the old
                // revision and are refused as stale.
                if (command.Arguments[0] == "profiles" && AssistApply.Revision(reply) is { } changed && changed == next + 1) next = changed;
            }
        }
        catch (Exception error) when (error is ClientException or ContractException)
        {
            outcome = error.Message;
        }
        Publish(mine, () =>
        {
            outcomes[index] = outcome;
            revision = next;
            Phase = AssistPhase.Idle;
        });
    }

    // Ends whatever run is going and makes what it was making stale. Callers hold the gate.
    private void Abandon()
    {
        cancelCurrent?.Invoke();
        generation++;
        Phase = AssistPhase.Idle;
    }

    // A new run: the one before is ended and everything it would produce is stale. Callers hold the gate or are about to.
    private (CancellationToken Token, int Generation) Begin(AssistPhase phase)
    {
        lock (gate)
        {
            cancelCurrent?.Invoke();
            releaseCurrent?.Invoke();
            var source = new CancellationTokenSource();
            (cancelCurrent, releaseCurrent) = (source.Cancel, source.Dispose);
            generation++;
            Phase = phase;
            Error = null;
            return (source.Token, generation);
        }
    }

    private bool Current(int mine)
    {
        lock (gate) return generation == mine;
    }

    private void ClearAnswer()
    {
        Result = null;
        RawOutput = null;
        Error = null;
        outcomes.Clear();
    }

    // What a run publishes only counts while it is still the sheet's current one; Stop, a new report and a close all change that.
    private void Publish(int mine, Action change)
    {
        lock (gate)
        {
            if (generation != mine) return;
            change();
        }
        Changed?.Invoke();
    }
}
