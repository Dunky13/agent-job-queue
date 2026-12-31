using System.Diagnostics;
using System.Text;

namespace AgentQueue.Core.Cli;

public sealed class ClientException(string message) : Exception(message)
{
    /// <summary>True only for <c>agent-remote configure</c>'s own refusal of the password (<c>"kind": "password"</c>): the one failure that is about the password field.</summary>
    public bool AboutPassword { get; init; }
}

public sealed record ProcessResult(int ExitCode, string Output);

/// <summary>Runs one controller process. The seam lets the client tests run without a daemon.</summary>
public interface IProcessRunner
{
    /// <summary>Returns the process' result, or throws <see cref="ClientException"/> for a missing executable, a deadline or an oversized answer.</summary>
    Task<ProcessResult> RunAsync(string executable, IReadOnlyList<string> arguments, string? input, TimeSpan timeout, CancellationToken cancellation);
}

/// <summary>
/// Spawns the controller the way the Swift client does: no shell, the answer drained while the child runs so a
/// full pipe cannot block it, a deadline that ends the child, and a bound on the answer's size.
/// </summary>
public sealed class ProcessRunner : IProcessRunner
{
    public const int MaxOutputBytes = 2_097_152;

    /// <summary>
    /// Takes every test-mode variable out of the environment handed to <c>agent-remote.exe</c>: all of <c>AGENT_REMOTE_*</c> and <c>AGENT_QUEUE_INSTALL_TEST_MODE</c>, which together are
    /// what its controller reads to move its state, settings and tools. This app never asks for a test mode, so whatever its own environment carries for one is not passed on.
    /// Any other program's environment is left alone. A function of the environment it is given, so a test needs no process-wide variable.
    /// </summary>
    public static void WithoutTestMode(IDictionary<string, string?> environment, string executable)
    {
        if (!string.Equals(Path.GetFileName(executable), "agent-remote.exe", StringComparison.OrdinalIgnoreCase)) return;
        foreach (var name in environment.Keys.Where(k => k.StartsWith("AGENT_REMOTE_", StringComparison.OrdinalIgnoreCase) || string.Equals(k, "AGENT_QUEUE_INSTALL_TEST_MODE", StringComparison.OrdinalIgnoreCase)).ToList())
            environment.Remove(name);
    }

    /// <summary>
    /// How a controller is started, which is the only way <see cref="RunAsync"/> starts one: no shell, its standard streams redirected, no window, and no test mode in the
    /// environment of <c>agent-remote.exe</c>. <paramref name="environment"/> stands in for the process's own environment, so a test needs no process-wide variable.
    /// </summary>
    public static ProcessStartInfo StartInfo(string executable, IReadOnlyList<string> arguments, IDictionary<string, string?>? environment = null)
    {
        var info = new ProcessStartInfo(executable)
        {
            RedirectStandardInput = true,
            RedirectStandardOutput = true,
            RedirectStandardError = true,
            StandardInputEncoding = new UTF8Encoding(encoderShouldEmitUTF8Identifier: false),
            StandardOutputEncoding = Encoding.UTF8,
            StandardErrorEncoding = Encoding.UTF8,
            UseShellExecute = false,
            CreateNoWindow = true,
            WorkingDirectory = Path.GetDirectoryName(executable) ?? "",
        };
        foreach (var argument in arguments) info.ArgumentList.Add(argument);
        if (environment is not null)
        {
            info.Environment.Clear();
            foreach (var (name, value) in environment) info.Environment[name] = value;
        }
        // The phone-access controller has test modes that move its state and settings, and are for the release checks run from a shell. This app never
        // asks for one, so whatever its own environment carries for them is not handed on (the Linux app does the same).
        WithoutTestMode(info.Environment, executable);
        return info;
    }

    public async Task<ProcessResult> RunAsync(string executable, IReadOnlyList<string> arguments, string? input, TimeSpan timeout, CancellationToken cancellation)
    {
        using var process = new Process { StartInfo = StartInfo(executable, arguments) };
        try
        {
            lock (ProcessLaunch.Gate) process.Start();
        }
        catch (Exception error) when (error is System.ComponentModel.Win32Exception or InvalidOperationException)
        {
            throw new ClientException($"Could not start {Path.GetFileName(executable)}: {error.Message}");
        }

        using var deadline = CancellationTokenSource.CreateLinkedTokenSource(cancellation);
        deadline.CancelAfter(timeout);
        var output = new BoundedOutput(MaxOutputBytes, () => Stop(process));
        var reads = new[] { output.PumpAsync(process.StandardOutput, stderr: false), output.PumpAsync(process.StandardError, stderr: true) };
        try
        {
            if (input is not null) await process.StandardInput.WriteAsync(input.AsMemory(), deadline.Token).ConfigureAwait(false);
            process.StandardInput.Close();
            await process.WaitForExitAsync(deadline.Token).ConfigureAwait(false);
            // A descendant that inherited a pipe can hold it open after the child exits, so the drain has the deadline too.
            await Task.WhenAll(reads).WaitAsync(deadline.Token).ConfigureAwait(false);
        }
        catch (OperationCanceledException) when (!cancellation.IsCancellationRequested)
        {
            Stop(process);
            throw new ClientException("The queue did not respond within " + (int)timeout.TotalSeconds + " seconds. Jobs continue independently. Refresh to check whether the change was applied.");
        }
        catch (OperationCanceledException)
        {
            Stop(process);
            throw;
        }
        if (output.Overflowed) throw new ClientException("The queue response exceeds the 2 MB display limit.");
        // A success is parsed, so only stdout counts; a failure shows everything the child said.
        return new ProcessResult(process.ExitCode, process.ExitCode == 0 ? output.Stdout : output.Combined);
    }

    private static void Stop(Process process)
    {
        try { if (!process.HasExited) process.Kill(entireProcessTree: true); }
        catch (InvalidOperationException) { /* already gone */ }
    }

    private sealed class BoundedOutput(int limit, Action onOverflow)
    {
        private readonly object gate = new();
        private readonly StringBuilder stdout = new(), combined = new();
        private int bytes;

        public bool Overflowed { get; private set; }
        public string Stdout { get { lock (gate) return stdout.ToString(); } }
        public string Combined { get { lock (gate) return combined.ToString(); } }

        public async Task PumpAsync(StreamReader reader, bool stderr)
        {
            var buffer = new char[4096];
            int count;
            while ((count = await reader.ReadAsync(buffer).ConfigureAwait(false)) > 0)
            {
                lock (gate)
                {
                    bytes += Encoding.UTF8.GetByteCount(buffer, 0, count);
                    if (bytes > limit) { Overflowed = true; onOverflow(); return; }
                    if (!stderr) stdout.Append(buffer, 0, count);
                    combined.Append(buffer, 0, count);
                }
            }
        }
    }
}
