using System.Diagnostics;
using System.Runtime.InteropServices;
using System.Runtime.Versioning;
using System.Security.AccessControl;
using System.Security.Principal;
using System.Text;
using System.Text.Json.Nodes;
using AgentQueue.Core.Cli;
using AgentQueue.Core.Shell;

namespace AgentQueue.Core.Tests;

/// <summary>A fact that starts real Windows processes; elsewhere it is reported as skipped, not as passed.</summary>
public sealed class FactWithProcessesAttribute : FactAttribute
{
    public FactWithProcessesAttribute()
    {
        if (!OperatingSystem.IsWindows()) Skip = "Needs Windows processes and Job Objects; the hosted Windows app tests run it.";
    }
}

/// <summary>
/// The harness runner against real processes: Windows PowerShell running a script is the stand-in harness (it reads standard input, prints, sleeps and starts a
/// child, which is all a harness does that matters here; the runner starts any program, and refusing a shell is Go's rule for a person's command, so a stand-in
/// may be one). Each property of ADR 0007 is checked by what the processes did, and the ones about ending a run (Stop, the timeout, the output cap and Quit)
/// by the processes really being gone: a Stop that did not kill leaves a process that sleeps for ten minutes, which fails the test by waiting for its end.
/// Nothing here asserts how long anything took.
/// </summary>
[SupportedOSPlatform("windows")]
public sealed class AssistHarnessTests : IDisposable
{
    private static readonly TimeSpan Bound = TimeSpan.FromSeconds(120);

    private readonly string directory = Directory.CreateTempSubdirectory("agent-queue-assist-harness").FullName;
    private readonly List<int> started = [];

    public void Dispose()
    {
        // A stand-in that a failed test left running is ended here, so a failure never leaves ten minutes of sleeping processes behind it.
        foreach (var pid in started) Kill(pid);
        // A test that failed may have left a read-only file; that must not hide the failure with another one.
        foreach (var file in Directory.EnumerateFiles(directory, "*", SearchOption.AllDirectories)) File.SetAttributes(file, FileAttributes.Normal);
        Directory.Delete(directory, recursive: true);
    }

    private static string PowerShell => Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.System), "WindowsPowerShell", "v1.0", "powershell.exe");

    private string InTemp(string name) => Path.Combine(directory, name);

    // A script is the stand-in harness; it is written without a byte order mark and without non-ASCII text, which Windows PowerShell 5.1 would read as ANSI.
    private AssistRun Script(string body, string prompt = "prompt", params string[] arguments)
    {
        var script = InTemp("stand-in-" + Guid.NewGuid().ToString("N") + ".ps1");
        File.WriteAllText(script, body, new UTF8Encoding(false));
        return new AssistRun([PowerShell, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", script, .. arguments], prompt);
    }

    // A harness that records itself (its process, a child it started and its working directory) in a file, then waits ten minutes.
    private const string Sleeper = """
        $psi = New-Object System.Diagnostics.ProcessStartInfo 'ping', '-n 600 127.0.0.1'
        $psi.UseShellExecute = $false
        $psi.CreateNoWindow = $true
        $child = [System.Diagnostics.Process]::Start($psi)
        Set-Content -Path $args[0] -Value ("$PID $($child.Id) " + (Get-Location).Path)
        Start-Sleep -Seconds 600
        """;

    // What a sleeper wrote, once it has: the wait is for that event, and its bound only makes a harness that never started fail, not hang.
    private async Task<(int Harness, int Child, string Directory)> Recorded(string file)
    {
        using var give = new CancellationTokenSource(Bound);
        while (true)
        {
            give.Token.ThrowIfCancellationRequested();
            try
            {
                var parts = File.ReadAllText(file).Split(' ', 3, StringSplitOptions.TrimEntries);
                if (parts.Length == 3 && int.TryParse(parts[0], out var harness) && int.TryParse(parts[1], out var child) && parts[2].Length > 0)
                {
                    started.AddRange([harness, child]);
                    return (harness, child, parts[2]);
                }
            }
            catch (IOException)
            {
                // Still being written.
            }
            await Task.Delay(25, give.Token);
        }
    }

    private static void AssertGone(int pid)
    {
        try
        {
            using var process = Process.GetProcessById(pid);
            Assert.True(process.WaitForExit(30_000), $"process {pid} is still running");
        }
        catch (ArgumentException)
        {
            // No such process: it is gone.
        }
    }

    private static void Kill(int pid)
    {
        try
        {
            using var process = Process.GetProcessById(pid);
            process.Kill();
        }
        catch (Exception error) when (error is ArgumentException or InvalidOperationException or System.ComponentModel.Win32Exception)
        {
            // Gone already.
        }
    }

    private static string Lines(string[] arguments) => string.Join("", arguments.Select(a => $"[{a}]\r\n"));

    // ---- What the harness is given ---------------------------------------------------------------------------------------------------

    [FactWithProcesses]
    public async Task ThePromptArrivesByteForByteOnStandardInput()
    {
        var prompt = "Report: é ✓ 日本語\r\nline two\n" + new string('x', 200_000);
        var run = Script("$in = [Console]::OpenStandardInput(); $out = [Console]::OpenStandardOutput(); $in.CopyTo($out); $out.Flush()", prompt);
        Assert.Equal(prompt, await new WindowsAssistHarness().RunAsync(run, CancellationToken.None).WaitAsync(Bound));
    }

    [FactWithProcesses]
    public async Task ArgumentsAreArgumentsAndNoShellReadsThem()
    {
        var marker = InTemp("a shell ran this");
        string[] arguments = ["a b", "\"quoted\"", $"& echo SHELL > \"{marker}\"", "pipe | caret ^ percent %PATH% semicolon ; paren (x)", "ends with a backslash \\", @"C:\dir with space\file", "x=\"y z\""];
        var run = Script("foreach ($a in $args) { [Console]::Out.Write('[' + $a + \"]`r`n\") }", "", arguments);
        Assert.Equal(Lines(arguments), await new WindowsAssistHarness().RunAsync(run, CancellationToken.None).WaitAsync(Bound));
        Assert.False(File.Exists(marker));
    }

    [FactWithProcesses]
    public async Task TheEnvironmentHoldsNothingOfThePersonsOrTheCIs()
    {
        const string secret = "AGENT_QUEUE_ASSIST_TEST_SECRET";
        Environment.SetEnvironmentVariable(secret, "do not send");
        try
        {
            var run = Script("Get-ChildItem Env: | ForEach-Object { [Console]::Out.Write($_.Name + \"`r`n\") }; [Console]::Out.Write('PATH=' + $env:PATH)");
            var output = await new WindowsAssistHarness().RunAsync(run, CancellationToken.None).WaitAsync(Bound);
            var names = output.Split("\r\n").Where(l => !l.StartsWith("PATH=", StringComparison.Ordinal)).ToList();
            Assert.DoesNotContain(secret, names, StringComparer.OrdinalIgnoreCase);
            Assert.DoesNotContain(names, n => n.StartsWith("GITHUB_", StringComparison.OrdinalIgnoreCase) || n.StartsWith("RUNNER_", StringComparison.OrdinalIgnoreCase));
            Assert.Contains("SystemRoot", names, StringComparer.OrdinalIgnoreCase);
            Assert.Contains("USERPROFILE", names, StringComparer.OrdinalIgnoreCase);
            Assert.StartsWith("PATH=" + Path.GetDirectoryName(PowerShell) + ";", output[output.IndexOf("PATH=", StringComparison.Ordinal)..], StringComparison.OrdinalIgnoreCase);
        }
        finally
        {
            Environment.SetEnvironmentVariable(secret, null);
        }
    }

    [FactWithProcesses]
    public async Task TheWorkingDirectoryIsANewPrivateDirectoryRemovedWithWhatTheHarnessLeftInItAndALinkIsNotFollowed()
    {
        var precious = Directory.CreateDirectory(InTemp("precious")).FullName;
        File.WriteAllText(Path.Combine(precious, "keep.txt"), "keep");
        var run = Script("""
            $here = (Get-Location).Path
            Set-Content -Path 'file.txt' -Value 'x'
            attrib +r 'file.txt'
            New-Item -ItemType Directory -Path 'sub' | Out-Null
            Set-Content -Path 'sub\inner.txt' -Value 'y'
            New-Item -ItemType Junction -Path 'link' -Target $args[0] | Out-Null
            [Console]::Out.Write($here)
            """, "", precious);
        var here = await new WindowsAssistHarness().RunAsync(run, CancellationToken.None).WaitAsync(Bound);
        Assert.StartsWith("agent-assist.", Path.GetFileName(here), StringComparison.Ordinal);
        Assert.False(Directory.Exists(here));
        // The junction was removed itself, and what it pointed to is as it was.
        Assert.Equal("keep", File.ReadAllText(Path.Combine(precious, "keep.txt")));
    }

    [FactWithProcesses]
    public async Task TheHarnessRunsInAJobThatEndsWithItsOwnerFromItsFirstLine()
    {
        var run = Script("""
            Add-Type -TypeDefinition @'
            using System;
            using System.Runtime.InteropServices;
            public static class JobFlags {
              [DllImport("kernel32.dll", SetLastError = true)] static extern bool QueryInformationJobObject(IntPtr job, int information, byte[] value, int size, out int returned);
              public static string Read() {
                var value = new byte[IntPtr.Size == 8 ? 144 : 112]; int returned;
                if (!QueryInformationJobObject(IntPtr.Zero, 9, value, value.Length, out returned)) return "error " + Marshal.GetLastWin32Error();
                return BitConverter.ToUInt32(value, 16).ToString();
              }
            }
            '@
            [Console]::Out.Write([JobFlags]::Read())
            """);
        var flags = await new WindowsAssistHarness().RunAsync(run, CancellationToken.None).WaitAsync(Bound);
        Assert.True(uint.TryParse(flags, out var limits), flags);
        Assert.Equal(0x2000u, limits & 0x2000u); // JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
        Assert.Equal(0u, limits & 0x800u); // JOB_OBJECT_LIMIT_BREAKAWAY_OK: nothing leaves the job
    }

    // ---- Ending a run ----------------------------------------------------------------------------------------------------------------

    [FactWithProcesses]
    public async Task StopEndsTheWholeTreeIncludingAGrandchildAndRemovesTheDirectory()
    {
        var file = InTemp("sleeper.txt");
        using var stop = new CancellationTokenSource();
        var running = new WindowsAssistHarness().RunAsync(Script(Sleeper, "", file), stop.Token);
        var (harness, child, here) = await Recorded(file);
        Assert.True(Directory.Exists(here));
        await stop.CancelAsync();
        await Assert.ThrowsAnyAsync<OperationCanceledException>(() => running).WaitAsync(Bound);
        AssertGone(harness);
        AssertGone(child);
        Assert.False(Directory.Exists(here));
    }

    // A clock the test moves by hand: the timeout is the harness's own 5 minutes, reached when the stand-in is known to be running and not when a runner's clock gets there.
    private sealed class ManualClock : TimeProvider
    {
        private readonly List<ManualTimer> timers = [];
        private TimeSpan now;

        public override ITimer CreateTimer(TimerCallback callback, object? state, TimeSpan dueTime, TimeSpan period)
        {
            var timer = new ManualTimer(callback, state, now + dueTime);
            lock (timers) timers.Add(timer);
            return timer;
        }

        public void Advance(TimeSpan by)
        {
            ManualTimer[] due;
            lock (timers)
            {
                now += by;
                due = [.. timers.Where(t => !t.Disposed && !t.Fired && t.Due <= now)];
            }
            foreach (var timer in due) timer.Fire();
        }

        private sealed class ManualTimer(TimerCallback callback, object? state, TimeSpan due) : ITimer
        {
            public TimeSpan Due { get; private set; } = due;
            public bool Disposed { get; private set; }
            public bool Fired { get; private set; }

            public void Fire()
            {
                Fired = true;
                callback(state);
            }

            public bool Change(TimeSpan dueTime, TimeSpan period)
            {
                Due = dueTime;
                return true;
            }

            public void Dispose() => Disposed = true;

            public ValueTask DisposeAsync()
            {
                Disposed = true;
                return ValueTask.CompletedTask;
            }
        }
    }

    [FactWithProcesses]
    public async Task TheTimeoutEndsTheWholeTreeToo()
    {
        var file = InTemp("sleeper.txt");
        var clock = new ManualClock();
        var running = new WindowsAssistHarness(WindowsAssistHarness.DefaultTimeout, clock: clock).RunAsync(Script(Sleeper, "", file), CancellationToken.None);
        // However long Windows PowerShell takes to start, its 5 minutes have not begun to run out: the clock moves when the stand-in has said it is there.
        var (harness, child, here) = await Recorded(file);
        Assert.False(running.IsCompleted);
        clock.Advance(WindowsAssistHarness.DefaultTimeout);
        var error = await Assert.ThrowsAsync<ClientException>(() => running).WaitAsync(Bound);
        Assert.Equal("The harness did not answer within 5 minutes and was stopped.", error.Message);
        AssertGone(harness);
        AssertGone(child);
        Assert.False(Directory.Exists(here));
    }

    [FactWithProcesses]
    public async Task TheOutputCapIsEnforcedWhileReadingAndEndsTheTree()
    {
        var file = InTemp("sleeper.txt");
        var flood = Sleeper.Replace("Start-Sleep -Seconds 600", "$o = [Console]::OpenStandardOutput(); $b = New-Object byte[] 65536; while ($true) { $o.Write($b, 0, $b.Length) }", StringComparison.Ordinal);
        var error = await Assert.ThrowsAsync<ClientException>(() => new WindowsAssistHarness(outputLimit: 10_000).RunAsync(Script(flood, "", file), CancellationToken.None).WaitAsync(Bound));
        Assert.Equal(AssistWords.Overflow, error.Message);
        var (harness, child, here) = await Recorded(file);
        AssertGone(harness);
        // The child does not read or write anything: only the end of its job ended it.
        AssertGone(child);
        Assert.False(Directory.Exists(here));
    }

    [FactWithProcesses]
    public async Task StandardOutputAndErrorAreDrainedAtOnceAndTheInputIsWrittenAtOnce()
    {
        // A harness that writes more than a pipe holds to both streams before it reads a byte of its input, with an input larger than a pipe holds: it can only
        // finish if nothing waits on one pipe while another is full.
        var run = Script("""
            $b = [System.Text.Encoding]::ASCII.GetBytes(('x' * 65536))
            $e = [Console]::OpenStandardError(); $o = [Console]::OpenStandardOutput()
            for ($i = 0; $i -lt 8; $i++) { $e.Write($b, 0, $b.Length); $o.Write($b, 0, $b.Length) }
            $in = [Console]::OpenStandardInput(); $n = 0; $buffer = New-Object byte[] 65536
            while (($read = $in.Read($buffer, 0, $buffer.Length)) -gt 0) { $n += $read }
            $tail = [System.Text.Encoding]::ASCII.GetBytes("`n$n")
            $o.Write($tail, 0, $tail.Length)
            """, new string('p', 3 * 1024 * 1024));
        var output = await new WindowsAssistHarness().RunAsync(run, CancellationToken.None).WaitAsync(Bound);
        Assert.Equal(8 * 65536 + 1 + 7, output.Length);
        Assert.EndsWith("\n3145728", output, StringComparison.Ordinal);
    }

    [FactWithProcesses]
    public async Task AFailureCarriesItsStatusAndTheLastOfStandardError()
    {
        var run = Script("[Console]::Error.Write(('e' * 5000) + 'END'); exit 3");
        var error = await Assert.ThrowsAsync<ClientException>(() => new WindowsAssistHarness().RunAsync(run, CancellationToken.None).WaitAsync(Bound));
        Assert.StartsWith("The harness failed (status 3).\n" + new string('e', 100), error.Message, StringComparison.Ordinal);
        Assert.EndsWith("END", error.Message, StringComparison.Ordinal);
        // The last 2 KiB, and not the whole of it.
        Assert.Equal("The harness failed (status 3).\n".Length + WindowsAssistHarness.ErrorLimit, error.Message.Length);
    }

    [FactWithProcesses]
    public async Task APromptTheHarnessNeverReadsIsNotAFailure()
    {
        var run = Script("[Console]::Out.Write('done')", new string('p', 3 * 1024 * 1024));
        Assert.Equal("done", await new WindowsAssistHarness().RunAsync(run, CancellationToken.None).WaitAsync(Bound));
    }

    // ---- What the harness inherits ---------------------------------------------------------------------------------------------------

    // A handle this app holds open and inheritable, with a marker in it, and its value given to the stand-in: an inherited handle keeps its value in the child, so the stand-in
    // looks at that value and says what is in it (PeekNamedPipe does not wait and fails on anything that is not a pipe with data).
    private async Task<string> WhatTheHarnessCanSeeOfAHandleAsync(WindowsAssistHarness harness, string marker)
    {
        using var server = new System.IO.Pipes.AnonymousPipeServerStream(System.IO.Pipes.PipeDirection.Out, HandleInheritability.Inheritable);
        await server.WriteAsync(Encoding.ASCII.GetBytes(marker));
        await server.FlushAsync();
        var run = Script("""
            Add-Type -TypeDefinition @'
            using System;
            using System.Runtime.InteropServices;
            public static class Probe {
              [DllImport("kernel32.dll", SetLastError = true)] static extern bool PeekNamedPipe(IntPtr pipe, byte[] buffer, int size, out int read, out int available, out int left);
              public static string Peek(long value) {
                var buffer = new byte[128]; int read, available, left;
                if (!PeekNamedPipe(new IntPtr(value), buffer, buffer.Length, out read, out available, out left)) return "nothing";
                return System.Text.Encoding.ASCII.GetString(buffer, 0, read);
              }
            }
            '@
            [Console]::Out.Write([Probe]::Peek([long]$args[0]))
            """, "", server.GetClientHandleAsString());
        return await harness.RunAsync(run, CancellationToken.None).WaitAsync(Bound);
    }

    [FactWithProcesses]
    public async Task TheHarnessGetsNoHandleButItsThree()
    {
        var marker = "planted-" + Guid.NewGuid().ToString("N");
        Assert.Equal("nothing", await WhatTheHarnessCanSeeOfAHandleAsync(new WindowsAssistHarness(), marker));
    }

    [FactWithProcesses]
    public async Task TheSameHandleIsInheritedWhenTheListOfThreeIsLeftOut()
    {
        // The negative control: started with every inheritable handle, the stand-in reads the marker, so the test above can fail.
        var marker = "planted-" + Guid.NewGuid().ToString("N");
        Assert.Equal(marker, await WhatTheHarnessCanSeeOfAHandleAsync(new WindowsAssistHarness { InheritEveryHandle = true }, marker));
    }

    // ---- What is refused before anything starts --------------------------------------------------------------------------------------

    [FactWithProcesses]
    public async Task WhatCouldNotRunSafelyIsRefusedAndNothingStarts()
    {
        var harness = new WindowsAssistHarness();
        async Task<string> Refused(params string[] command) => (await Assert.ThrowsAsync<ClientException>(() => harness.RunAsync(new AssistRun(command, "p"), CancellationToken.None))).Message;
        Assert.Equal(AssistWords.NotAbsolute, await Refused());
        Assert.Equal(AssistWords.NotAbsolute, await Refused("claude.exe"));
        Assert.Equal(AssistWords.NotAbsolute, await Refused("/usr/local/bin/claude"));
        Assert.Equal(AssistWords.NotAbsolute, await Refused(@"\relative\drive.exe"));
        // A script would start the command interpreter, whatever its argument list says.
        Assert.Equal(AssistWords.NotProgram, await Refused(@"C:\tools\run.cmd"));
        Assert.Equal(AssistWords.NotProgram, await Refused(@"C:\tools\run.BAT"));
        Assert.Equal(AssistWords.NotProgram, await Refused(@"C:\tools\run.ps1"));
        Assert.Equal(AssistWords.NotProgram, await Refused(@"C:\tools\harness"));
        Assert.Equal(AssistWords.BadArgument, await Refused(PowerShell, "a\0b"));
        Assert.Equal(AssistWords.TooLong, await Refused(PowerShell, new string('a', 33_000)));
        var absent = await Refused(InTemp("absent.exe"));
        Assert.StartsWith("Could not start the harness: ", absent, StringComparison.Ordinal);
        await Assert.ThrowsAnyAsync<OperationCanceledException>(() => harness.RunAsync(Script("exit 0"), new CancellationToken(canceled: true)));
    }

    // ---- Quit ------------------------------------------------------------------------------------------------------------------------

    private sealed class Quitting(IAssistHarness harness, string prepared) : IAssistBackend
    {
        public Task<string> RunAsync(QueueCommand command, CancellationToken cancellation) => Task.FromResult(prepared);

        public Task<string> RunHarnessAsync(AssistRun run, CancellationToken cancellation) => harness.RunAsync(run, cancellation);

        public Task<string> ParseAsync(string answer, CancellationToken cancellation) => throw new InvalidOperationException("The answer of a harness that was quit is never decoded.");
    }

    [FactWithProcesses]
    public async Task QuitStopsTheRunTheTreeAndRemovesThePrivateDirectory()
    {
        var file = InTemp("sleeper.txt");
        var run = Script(Sleeper, "", file);
        var prepared = JsonNode.Parse(Repository.Fixture("assist-prepared.json"))!.AsObject();
        prepared["command"] = new JsonArray(run.Command.Select(a => (JsonNode)JsonValue.Create(a)!).ToArray());
        var session = new AssistSession(new Quitting(new WindowsAssistHarness(), prepared.ToJsonString()));
        await session.OpenAsync();
        Assert.Equal(run.Command, session.Prepared!.Command);
        var sending = session.SendAsync();
        var (harness, child, here) = await Recorded(file);
        Assert.True(Directory.Exists(here));
        await session.QuitAsync().WaitAsync(Bound);
        // Quit returned only once the run had ended: the processes are gone and the directory is removed, with nothing left to wait for.
        AssertGone(harness);
        AssertGone(child);
        Assert.False(Directory.Exists(here));
        await sending.WaitAsync(Bound);
        Assert.Null(session.Result);
        Assert.Null(session.Error);
    }

    // ---- The private directory -------------------------------------------------------------------------------------------------------

    [FactWithProcesses]
    public void ThePrivateDirectoryGrantsOnlyTheCurrentUserAndInheritsNothing()
    {
        var user = WindowsIdentity.GetCurrent().User!;
        using var created = PrivateDirectory.Create(directory);
        Assert.True(PrivateDirectory.OnlyTheUser(created.Path, user));
        Assert.Empty(Directory.EnumerateFileSystemEntries(created.Path));
        var access = new DirectoryInfo(created.Path).GetAccessControl();
        Assert.True(access.AreAccessRulesProtected);
        // The check can fail: a directory that inherits its parent's list, and one that grants another principal, are not private.
        var inherited = Directory.CreateDirectory(InTemp("inherited")).FullName;
        Assert.False(PrivateDirectory.OnlyTheUser(inherited, user));
        var shared = Directory.CreateDirectory(InTemp("shared")).FullName;
        var security = new DirectoryInfo(shared).GetAccessControl();
        security.SetAccessRuleProtection(isProtected: true, preserveInheritance: false);
        security.AddAccessRule(new FileSystemAccessRule(user, FileSystemRights.FullControl, AccessControlType.Allow));
        security.AddAccessRule(new FileSystemAccessRule(new SecurityIdentifier(WellKnownSidType.WorldSid, null), FileSystemRights.ReadAndExecute, AccessControlType.Allow));
        new DirectoryInfo(shared).SetAccessControl(security);
        Assert.False(PrivateDirectory.OnlyTheUser(shared, user));
    }

    [FactWithProcesses]
    public void ThePrivateDirectoryIsRemovedWithWhatIsInItAndALinkInItIsNotFollowed()
    {
        var precious = Directory.CreateDirectory(InTemp("precious")).FullName;
        File.WriteAllText(Path.Combine(precious, "keep.txt"), "keep");
        var created = PrivateDirectory.Create(directory);
        var here = created.Path;
        File.WriteAllText(Path.Combine(here, "read-only.txt"), "x");
        File.SetAttributes(Path.Combine(here, "read-only.txt"), FileAttributes.ReadOnly);
        Directory.CreateDirectory(Path.Combine(here, "sub", "deeper"));
        File.WriteAllText(Path.Combine(here, "sub", "deeper", "inner.txt"), "y");
        using (var link = Process.Start(new ProcessStartInfo("cmd.exe", ["/c", "mklink", "/J", Path.Combine(here, "link"), precious]) { CreateNoWindow = true, UseShellExecute = false, RedirectStandardOutput = true })!)
        {
            link.StandardOutput.ReadToEnd();
            link.WaitForExit();
            Assert.Equal(0, link.ExitCode);
        }
        Assert.True(File.Exists(Path.Combine(here, "link", "keep.txt")));
        created.Dispose();
        Assert.True(created.Removed);
        Assert.False(Directory.Exists(here));
        Assert.Equal("keep", File.ReadAllText(Path.Combine(precious, "keep.txt")));
    }

    [FactWithProcesses]
    public void AReadOnlyFileLinkedToAFileOutsideKeepsItsAttributes()
    {
        var outside = InTemp("outside.txt");
        File.WriteAllText(outside, "x");
        File.SetAttributes(outside, FileAttributes.ReadOnly);
        var created = PrivateDirectory.Create(directory);
        var linked = Path.Combine(created.Path, "linked.txt");
        using (var link = Process.Start(new ProcessStartInfo("cmd.exe", ["/c", "mklink", "/H", linked, outside]) { CreateNoWindow = true, UseShellExecute = false, RedirectStandardOutput = true })!)
        {
            link.StandardOutput.ReadToEnd();
            link.WaitForExit();
            Assert.Equal(0, link.ExitCode);
        }
        created.Dispose();
        // The delete is by handle and ignores the read-only attribute: the link goes, the directory goes, and the file outside is as it was (attributes belong to the file and not to the link).
        Assert.True(created.Removed);
        Assert.False(Directory.Exists(created.Path));
        Assert.True(File.Exists(outside));
        Assert.True(File.GetAttributes(outside).HasFlag(FileAttributes.ReadOnly));
        File.SetAttributes(outside, FileAttributes.Normal);
    }

    [FactWithProcesses]
    public void AFileDeepPastTwoHundredAndSixtyCharactersIsRemovedWithItsDirectory()
    {
        var created = PrivateDirectory.Create(directory);
        var deep = created.Path;
        while (deep.Length < 330) deep = Path.Combine(deep, new string('d', 60));
        Directory.CreateDirectory(deep);
        var file = Path.Combine(deep, "answer.txt");
        File.WriteAllText(file, "x");
        File.SetAttributes(file, FileAttributes.ReadOnly);
        Assert.True(file.Length > 260);
        created.Dispose();
        Assert.True(created.Removed);
        Assert.False(Directory.Exists(created.Path));
    }

    [FactWithProcesses]
    public void APathIsMadeExtendedOnceAndAShareHasItsOwnForm()
    {
        Assert.Equal(@"\\?\C:\a\b", PrivateDirectory.Extended(@"C:\a\b"));
        Assert.Equal(@"\\?\C:\a\b", PrivateDirectory.Extended(@"\\?\C:\a\b"));
        Assert.Equal(@"\\?\UNC\server\share\a", PrivateDirectory.Extended(@"\\server\share\a"));
    }

    [FactWithProcesses]
    public void ADirectoryThatCannotBeRemovedIsSaidInTheLeftoverLog()
    {
        var log = InTemp("leftovers.log");
        Leftover.Note(@"C:\temp\agent-assist.abc", "a process it started did not end", log);
        Leftover.Note(@"C:\temp\agent-assist.def", "its files could not be removed", log);
        var lines = File.ReadAllLines(log);
        Assert.Equal(2, lines.Length);
        Assert.Contains(@"C:\temp\agent-assist.abc was left behind: a process it started did not end.", lines[0], StringComparison.Ordinal);
    }

    // ---- The command line ------------------------------------------------------------------------------------------------------------

    [DllImport("shell32.dll", CharSet = CharSet.Unicode, SetLastError = true)]
    private static extern IntPtr CommandLineToArgvW(string line, out int count);

    [DllImport("kernel32.dll")]
    private static extern IntPtr LocalFree(IntPtr memory);

    [FactWithProcesses]
    public void TheCommandLineIsReadBackAsTheSameArgumentsByWindows()
    {
        string[] arguments =
        [
            "", " ", "plain", "a b", "tab\there", "a\"b", "\"", "\"\"", "a\\", "a b\\", "a\\\\", "a\\\\\"b", "a\\\"b c", "\\\\server\\share\\dir with space\\", "C:\\Program Files\\x\\",
            "--tools", "x=\"y z\"", "& whoami", "100%", "é✓日本語", "end\\\\\\", "\\\"", "'single' \"double\"",
        ];
        var line = AssistCommandLine.Line(["C:\\tools\\prog.exe", .. arguments]);
        var list = CommandLineToArgvW(line, out var count);
        Assert.NotEqual(IntPtr.Zero, list);
        try
        {
            var read = Enumerable.Range(0, count).Select(i => Marshal.PtrToStringUni(Marshal.ReadIntPtr(list, i * IntPtr.Size))!).ToList();
            Assert.Equal(["C:\\tools\\prog.exe", .. arguments], read);
        }
        finally
        {
            _ = LocalFree(list);
        }
    }
}
