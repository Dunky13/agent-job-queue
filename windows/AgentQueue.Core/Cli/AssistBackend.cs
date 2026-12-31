using System.Runtime.Versioning;
using System.Text;

namespace AgentQueue.Core.Cli;

/// <summary>
/// The real world behind Ask agent: the controller through <see cref="QueueClient"/>, the harness through <see cref="IAssistHarness"/>, and a harness's answer
/// handed to Go for decoding in a private file, which is removed whatever happens (<c>assist parse FILE</c> takes a path, and the Mac does the same).
/// </summary>
[SupportedOSPlatform("windows")]
public sealed class AssistBackend(QueueClient client, IAssistHarness harness) : IAssistBackend
{
    public Task<string> RunAsync(QueueCommand command, CancellationToken cancellation) => client.RunAsync(command, cancellation);

    public Task<string> RunHarnessAsync(AssistRun run, CancellationToken cancellation) => harness.RunAsync(run, cancellation);

    public async Task<string> ParseAsync(string answer, CancellationToken cancellation)
    {
        // Making a directory with its own access list is the disk's and Windows' work, and the caller may be the window's thread.
        using var directory = await Task.Run(() => PrivateDirectory.Create(), CancellationToken.None).ConfigureAwait(false);
        var file = Path.Combine(directory.Path, "answer.txt");
        // CreateNew: the file is the one this run makes, and nothing already there is written over.
        await using (var stream = new FileStream(file, FileMode.CreateNew, FileAccess.Write, FileShare.None))
        {
            await stream.WriteAsync(new UTF8Encoding(false).GetBytes(answer), cancellation).ConfigureAwait(false);
        }
        return await client.RunAsync(QueueCommand.AssistParse(file), cancellation).ConfigureAwait(false);
    }
}
