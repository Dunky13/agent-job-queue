using System.Text;
using AgentQueue.Core.Shell;

namespace AgentQueue.Core.Cli;

/// <summary>The job's output as the inspector shows it: the latest 64 KB of its log, as the Mac's <c>QueueClient.logTail</c> reads it.</summary>
public static class LogTail
{
    public const int Limit = 65_536;

    public static async Task<string> ReadAsync(string path, CancellationToken cancellation = default)
    {
        // The worker is still writing the log, and Explorer or an editor may have it open: share every way.
        await using var stream = new FileStream(path, FileMode.Open, FileAccess.Read, FileShare.ReadWrite | FileShare.Delete, 1, FileOptions.Asynchronous | FileOptions.SequentialScan);
        var start = Math.Max(0, stream.Length - Limit);
        stream.Seek(start, SeekOrigin.Begin);
        var buffer = new byte[Limit];
        var filled = 0;
        while (filled < buffer.Length)
        {
            var count = await stream.ReadAsync(buffer.AsMemory(filled), cancellation).ConfigureAwait(false);
            if (count == 0) break;
            filled += count;
        }
        // A lossy decode, as the Mac's: bytes that are not UTF-8 show as the replacement character.
        var text = new UTF8Encoding(false, false).GetString(buffer, 0, filled);
        if (start > 0) return DetailWords.Cut + "\n\n" + text;
        return text.Length == 0 ? DetailWords.NoOutput : text;
    }
}
