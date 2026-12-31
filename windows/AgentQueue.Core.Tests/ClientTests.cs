using AgentQueue.Core.Cli;
using AgentQueue.Core.Contract;
using AgentQueue.Core.Shell;

namespace AgentQueue.Core.Tests;

[Collection(LaunchGateTests.Collection)]
public sealed class ClientTests : IDisposable
{
    private readonly string directory = Directory.CreateTempSubdirectory("agent-queue-client").FullName;

    public void Dispose() => Directory.Delete(directory, recursive: true);

    private sealed class FakeRunner(ProcessResult result) : IProcessRunner
    {
        public string? Executable { get; private set; }
        public IReadOnlyList<string> Arguments { get; private set; } = [];
        public TimeSpan Timeout { get; private set; }

        public Task<ProcessResult> RunAsync(string executable, IReadOnlyList<string> arguments, string? input, TimeSpan timeout, CancellationToken cancellation)
        {
            Executable = executable;
            Arguments = arguments;
            Timeout = timeout;
            return Task.FromResult(result);
        }
    }

    private QueueClient Client(ProcessResult result, out FakeRunner runner, bool controllerPresent = true)
    {
        if (controllerPresent) File.WriteAllText(Path.Combine(directory, "agent-heavy.exe"), "");
        runner = new FakeRunner(result);
        return new QueueClient(directory, runner);
    }

    [Fact]
    public async Task AdviceIsReadWithinTheStatusDeadlineAndParsedStrictly()
    {
        var client = Client(new ProcessResult(0, Repository.Fixture("learning-advice.json")), out var runner);
        var advice = await client.AdviceAsync();
        Assert.Equal("Lower", advice.Word);
        Assert.Equal(["advice", "--json"], runner.Arguments);
        Assert.Equal(TimeSpan.FromSeconds(8), runner.Timeout);
        client = Client(new ProcessResult(0, "{\"word\": \"Lower\"}"), out _);
        await Assert.ThrowsAsync<ContractException>(() => client.AdviceAsync());
        client = Client(new ProcessResult(1, "no history"), out _);
        var failure = await Assert.ThrowsAsync<ClientException>(() => client.AdviceAsync());
        Assert.Equal("no history", failure.Message);
    }

    [Fact]
    public async Task TheHeadroomIsReadWithinTheStatusDeadlineAndParsedStrictly()
    {
        var client = Client(new ProcessResult(0, Repository.Fixture("learning-settings.json")), out var runner);
        var settings = await client.SettingsAsync();
        Assert.Equal(10, settings.HeadroomMemory);
        Assert.Equal(["settings", "get"], runner.Arguments);
        Assert.Equal(TimeSpan.FromSeconds(8), runner.Timeout);
        client = Client(new ProcessResult(0, "{\"headroom.cpu\": 10}"), out _);
        await Assert.ThrowsAsync<ContractException>(() => client.SettingsAsync());
        client = Client(new ProcessResult(1, "the settings file is not private"), out _);
        var failure = await Assert.ThrowsAsync<ClientException>(() => client.SettingsAsync());
        Assert.Equal("the settings file is not private", failure.Message);
    }

    [Fact]
    public async Task StatusRunsTheInstalledControllerWithTheSwiftArguments()
    {
        var client = Client(new ProcessResult(0, Repository.Fixture("queue.json")), out var runner);
        var (snapshot, raw) = await client.StatusAsync();
        Assert.Contains("statusWord", raw, StringComparison.Ordinal);
        Assert.Equal(["status", "--json"], runner.Arguments);
        Assert.Equal(TimeSpan.FromSeconds(8), runner.Timeout);
        Assert.Equal(Path.Combine(directory, "agent-heavy.exe"), runner.Executable);
        Assert.Equal("Running", snapshot.Queue.StatusWord);
    }

    [Fact]
    public async Task AContractViolationIsVisible()
    {
        var client = Client(new ProcessResult(0, "{\"jobs\": [], \"queue\": {}, \"updatedAt\": \"x\"}"), out _);
        await Assert.ThrowsAsync<ContractException>(() => client.StatusAsync());
    }

    [Fact]
    public async Task AChangeReturnsGosSentence()
    {
        var client = Client(new ProcessResult(0, Repository.Fixture("action-result.json")), out var runner);
        Assert.Equal("Job #12 moved to the front of its lane.", await client.ChangeAsync(QueueCommand.JobAction("next", 12)));
        Assert.Equal(["next", "12", "--json"], runner.Arguments);
    }

    [Fact]
    public async Task AFailureShowsTheControllersWords()
    {
        var client = Client(new ProcessResult(1, "  This job is no longer available to cancel.\n"), out _);
        var error = await Assert.ThrowsAsync<ClientException>(() => client.RunAsync(QueueCommand.JobAction("cancel", 3)));
        Assert.Equal("This job is no longer available to cancel.", error.Message);
        client = Client(new ProcessResult(2, ""), out _);
        error = await Assert.ThrowsAsync<ClientException>(() => client.RunAsync(QueueCommand.Status));
        Assert.Equal("Queue command failed (2).", error.Message);
    }

    [Fact]
    public async Task StructuredErrorsAreDecodedOnlyWhenAsked()
    {
        var command = QueueCommand.Status with { DecodesStructuredErrors = true };
        var client = Client(new ProcessResult(1, Repository.Fixture("controller-error.json")), out _);
        Assert.Equal("Invalid workload profile operation", (await Assert.ThrowsAsync<ClientException>(() => client.RunAsync(command))).Message);
        Assert.Contains("error", (await Assert.ThrowsAsync<ClientException>(() => client.RunAsync(QueueCommand.Status))).Message, StringComparison.Ordinal);
    }

    [Fact]
    public async Task AMissingControllerIsReported()
    {
        var client = Client(new ProcessResult(0, ""), out _, controllerPresent: false);
        var error = await Assert.ThrowsAsync<ClientException>(() => client.StatusAsync());
        Assert.Contains("agent-heavy.exe is missing", error.Message, StringComparison.Ordinal);
    }

    [Fact]
    public async Task OversizedInputIsRefusedBeforeSpawning()
    {
        var client = Client(new ProcessResult(0, ""), out var runner);
        await Assert.ThrowsAsync<ClientException>(() => client.RunAsync(QueueCommand.Status with { Input = new string('x', 16_385) }));
        Assert.Null(runner.Executable);
    }

    [Fact]
    public async Task TheRunnerReturnsOutputAndExitStatus()
    {
        var host = Environment.GetEnvironmentVariable("DOTNET_HOST_PATH") ?? "dotnet";
        var ok = await new ProcessRunner().RunAsync(host, ["--version"], null, TimeSpan.FromSeconds(30), CancellationToken.None);
        Assert.Equal(0, ok.ExitCode);
        Assert.NotEmpty(ok.Output.Trim());
        var failed = await new ProcessRunner().RunAsync(host, ["no-such-command-or-file.dll"], null, TimeSpan.FromSeconds(30), CancellationToken.None);
        Assert.NotEqual(0, failed.ExitCode);
        Assert.NotEmpty(failed.Output);
    }

    private static (string Exe, string[] Args) Sleeper() => OperatingSystem.IsWindows() ? ("ping", ["-n", "60", "127.0.0.1"]) : ("sleep", ["60"]);

    private static (string Exe, string[] Args) Flooder() => OperatingSystem.IsWindows()
        ? ("cmd", ["/c", "for /l %i in (1,1,400000) do @echo 0123456789012345678901234567890123456789"])
        : ("yes", ["0123456789012345678901234567890123456789"]);

    [Fact]
    public async Task AChildThatNeverExitsEndsAtTheDeadline()
    {
        var (exe, args) = Sleeper();
        var error = await Assert.ThrowsAsync<ClientException>(() => new ProcessRunner().RunAsync(exe, args, null, TimeSpan.FromMilliseconds(500), CancellationToken.None));
        Assert.Contains("did not respond", error.Message, StringComparison.Ordinal);
    }

    [Fact]
    public async Task AnOversizedAnswerIsRefusedAndStopsTheChild()
    {
        var (exe, args) = Flooder();
        var error = await Assert.ThrowsAsync<ClientException>(() => new ProcessRunner().RunAsync(exe, args, null, TimeSpan.FromSeconds(60), CancellationToken.None));
        Assert.Contains("2 MB", error.Message, StringComparison.Ordinal);
    }

    [Fact]
    public async Task TheRunnerReportsAMissingExecutable()
    {
        await Assert.ThrowsAsync<ClientException>(() => new ProcessRunner().RunAsync(Path.Combine(directory, "absent.exe"), [], null, TimeSpan.FromSeconds(5), CancellationToken.None));
    }

    [Fact]
    public void ThePagesKeepTheMacOrderAndWords()
    {
        Assert.Equal(
            ["Queue", "Learning", "System", "General", "Scheduling", "Agents", "Phone access", "About and updates", "Permissions"],
            AppDestination.All.Select(d => d.Title));
        Assert.Equal(["Queue", "Learning", "System"], AppDestination.Sections.Select(d => d.Title));
        Assert.Equal(6, AppDestination.Settings.Count());
        Assert.All(AppDestination.All, d => Assert.DoesNotContain("Mac", d.Subtitle, StringComparison.Ordinal));
        Assert.All(AppDestination.All, d => Assert.Single(d.Glyph));
    }
}
