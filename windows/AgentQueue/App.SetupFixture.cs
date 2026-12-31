#if TEST_HOOKS
using AgentQueue.Core.Cli;
using AgentQueue.Core.Supervision;

namespace AgentQueue;

public partial class App
{
    private RecordedSetupAnswers? recordedSetup;

    // A recorded answer of `setup next`, through the same check and the same page as a real one: the screenshots and the proof need no helpers, and a
    // run that swaps the recording and presses Check again shows the page moving between states.
    private void ShowRecordedSetup(string path)
    {
        recordedSetup = new RecordedSetupAnswers(path);
        var check = new SetupCheck(recordedSetup, "agent-heavy.exe");
        window!.SwapRecordedSetup = recordedSetup.Use;
        SetupState? previous = null;
        async Task Ask()
        {
            window.ShowSetup(SetupState.Checking);
            var next = await check.AskAsync();
            // As the supervisor does: an answer that says what the last one said is that one.
            if (previous is { } before && before.Same(next)) next = before;
            previous = next;
            window.ShowSetup(next);
        }
        Fault.Run(async () =>
        {
            window.ShowSetup(SetupState.Checking, Ask);
            await Ask();
        });
    }
}

/// <summary>What the page's proof swaps: the file a recorded run reads its answer from.</summary>
internal sealed class RecordedSetupAnswers(string path) : IProcessRunner
{
    private string current = path;

    public void Use(string other) => current = other;

    public Task<ProcessResult> RunAsync(string executable, IReadOnlyList<string> arguments, string? input, TimeSpan timeout, CancellationToken cancellation) =>
        Task.FromResult(new ProcessResult(0, File.ReadAllText(current)));
}
#endif
