using System.Text.Json;
using System.Text.Json.Nodes;
using AgentQueue.Core.Cli;
using AgentQueue.Core.Contract;
using AgentQueue.Core.Shell;

namespace AgentQueue.Core.Tests;

/// <summary>
/// Settings > Phone access: its words against the shared record (<c>ui-copy.json</c>, <c>phonePage</c>), its contract against the answers and failures Go
/// writes on Windows (<c>remote-status-*-windows.json</c> and <c>remote-failure-*.json</c>, pinned by <c>TestStatusContractGoldenWindows</c>), the commands
/// it sends (the password on standard input and nowhere else) and what it does with Go's answers.
/// </summary>
public sealed class PhoneTests : IDisposable
{
    private readonly string directory = Directory.CreateTempSubdirectory("agent-queue-phone").FullName;

    public void Dispose() => Directory.Delete(directory, recursive: true);

    private static JsonElement Page()
    {
        using var copy = JsonDocument.Parse(Repository.Fixture("ui-copy.json"));
        return copy.RootElement.GetProperty("phonePage").Clone();
    }

    private static RemoteStatus Recorded(string state) => RemoteStatus.Parse(Repository.Fixture($"remote-status-{state}-windows.json"));

    private static string Edited(Action<JsonObject> edit, string state = "ready")
    {
        var root = JsonNode.Parse(Repository.Fixture($"remote-status-{state}-windows.json"))!.AsObject();
        edit(root);
        return root.ToJsonString();
    }

    private sealed class Runner(ProcessResult result) : IProcessRunner
    {
        public string? Executable { get; private set; }
        public IReadOnlyList<string> Arguments { get; private set; } = [];
        public string? Input { get; private set; }
        public TimeSpan Timeout { get; private set; }

        public Task<ProcessResult> RunAsync(string executable, IReadOnlyList<string> arguments, string? input, TimeSpan timeout, CancellationToken cancellation)
        {
            (Executable, Arguments, Input, Timeout) = (executable, arguments, input, timeout);
            return Task.FromResult(result);
        }
    }

    private QueueClient Client(ProcessResult result, out Runner runner)
    {
        File.WriteAllText(Path.Combine(directory, "agent-remote.exe"), "");
        runner = new Runner(result);
        return new QueueClient(directory, runner);
    }

    [Fact]
    public void ThePhoneAccessCopyIsTheSharedCopy()
    {
        var page = Page();
        string Text(string key) => page.GetProperty(key).GetString()!;
        Assert.Equal([PhoneWords.Access, PhoneWords.Allow, PhoneWords.SetPassword, PhoneWords.SignIn, PhoneWords.Username, PhoneWords.NewPassword, PhoneWords.Hint, PhoneWords.NoSpecial, PhoneWords.Update, PhoneWords.SaveEnable, PhoneWords.Connect, PhoneWords.NoAddress, PhoneWords.CopyAddress, PhoneWords.Copied, PhoneWords.Open, PhoneWords.Vpn],
            [Text("access"), Text("allow"), Text("setPassword"), Text("signIn"), Text("username"), Text("newPassword"), Text("hint"), Text("noSpecial"), Text("update"), Text("saveEnable"), Text("connect"), Text("noAddress"), Text("copyAddress"), Text("copied"), Text("open"), Text("vpn")]);
        Assert.Equal(page.GetProperty("status").EnumerateArray().Select(s => s.GetString()), [PhoneWords.Attention, PhoneWords.Applying, PhoneWords.Loading, PhoneWords.Unavailable, PhoneWords.Running, PhoneWords.Waiting, PhoneWords.Off]);
        Assert.Equal(page.GetProperty("notices").EnumerateArray().Select(s => s.GetString()), [PhoneWords.Enabled, PhoneWords.Disabled, PhoneWords.SavedEnabled, PhoneWords.Updated]);
        var steps = page.GetProperty("steps").EnumerateArray().Select(s => (s[0].GetString()!, s[1].GetString()!)).ToArray();
        Assert.Equal(steps.AsEnumerable(), PhoneWords.MacSteps.AsEnumerable());
        // The Mac's first step names a share sheet, Finder and AirDrop, which Windows has none of; the other three are the Mac's.
        Assert.Equal(steps[0].Item1, PhoneWords.Step(0).Title);
        Assert.NotEqual(steps[0].Item2, PhoneWords.Step(0).Explanation);
        Assert.DoesNotContain("Finder", PhoneWords.Step(0).Explanation, StringComparison.Ordinal);
        Assert.DoesNotContain("AirDrop", PhoneWords.Step(0).Explanation, StringComparison.Ordinal);
        Assert.Equal(steps.Skip(1), Enumerable.Range(1, 3).Select(PhoneWords.Step));
        Assert.Equal("Show in Explorer", PhoneWords.ShowInExplorer);
    }

    [Fact]
    public void EveryAnswerGoWritesOnWindowsParses()
    {
        var off = Recorded("off");
        Assert.False(off.Configured || off.Enabled || off.HasAddress);
        Assert.Null(off.FirewallRule);
        Assert.Null(off.Firewall);
        var saved = Recorded("saved");
        Assert.True(saved.Configured && !saved.Enabled && saved.HasAddress);
        Assert.Equal(FirewallRuleState.Missing, saved.FirewallRule!.State);
        var ready = Recorded("ready");
        Assert.True(ready.Running && ready.Enabled);
        Assert.Equal("https://192.168.1.20:8443/", ready.Url);
        Assert.Equal("agent", ready.Username);
        Assert.Equal(@"C:\Users\queue-account\AppData\Local\agent-heavy\state\remote\caddy\pki\authorities\local\root.crt", ready.CertificatePath);
        Assert.Equal(FirewallRuleState.Allowed, ready.FirewallRule!.State);
        Assert.Null(ready.Error);
        Assert.Equal("Remote service is not running", Recorded("attention").Error);
        Assert.Contains("Private", Recorded("public").Error, StringComparison.Ordinal);
        Assert.Equal(FirewallRuleState.Blocked, Recorded("blocked").FirewallRule!.State);
        Assert.Equal(FirewallRuleState.Changed, Recorded("changed").FirewallRule!.State);
        Assert.Null(Recorded("unchecked").FirewallRule);
    }

    [Fact]
    public void ALinuxAnswerIsNotAWindowsOne()
    {
        // Linux's Go has no firewallRule: this reader is Windows' and asks for it, so the other platform's answer is refused, not half-read.
        Assert.Throws<ContractException>(() => RemoteStatus.Parse(Repository.Fixture("remote-status-ready-linux.json")));
    }

    public static TheoryData<string, string> Unbelievable() => new()
    {
        { "serving while off", "{\"enabled\":false,\"running\":true}" },
        { "on with no password", "{\"configured\":false,\"enabled\":true,\"running\":false,\"url\":\"\"}" },
        { "an address before setup", "{\"configured\":false,\"enabled\":false,\"running\":false}" },
        { "an http address", "{\"url\":\"http://192.168.1.20:8443/\"}" },
        { "another port", "{\"url\":\"https://192.168.1.20:9000/\"}" },
        { "no port", "{\"url\":\"https://192.168.1.20/\"}" },
        { "a path", "{\"url\":\"https://192.168.1.20:8443/admin\"}" },
        { "an account", "{\"url\":\"https://me@192.168.1.20:8443/\"}" },
        { "a query", "{\"url\":\"https://192.168.1.20:8443/?x=1\"}" },
        { "a fragment", "{\"url\":\"https://192.168.1.20:8443/#x\"}" },
        { "a space", "{\"url\":\"https://192.168.1.20:8443/ \"}" },
        { "a low port", "{\"port\":80,\"url\":\"https://192.168.1.20:80/\"}" },
        { "an empty username", "{\"username\":\"\"}" },
        { "a control character in the username", "{\"username\":\"ag\\u0007ent\"}" },
        { "a relative certificate", "{\"certificatePath\":\"root.crt\"}" },
        { "a Unix certificate", "{\"certificatePath\":\"/srv/root.crt\"}" },
        { "an empty error", "{\"error\":\"\"}" },
        { "a firewall with no commands", "{\"firewall\":{\"message\":\"m\",\"commands\":[]}}" },
        { "Linux's firewall advice, which Windows never gets", "{\"firewall\":{\"message\":\"m\",\"commands\":[\"c\"]}}" },
        { "a rule's state before a password is saved", "{\"configured\":false,\"enabled\":false,\"running\":false,\"url\":\"\"}" },
        { "an empty firewall rule sentence", "{\"firewallRule\":{\"state\":\"allowed\",\"message\":\"\"}}" },
    };

    [Theory]
    [MemberData(nameof(Unbelievable))]
    public void AnAnswerThatCannotBeTrueIsRefused(string what, string change)
    {
        var edit = JsonNode.Parse(change)!.AsObject();
        var refused = Assert.Throws<ContractException>(() => RemoteStatus.Parse(Edited(root =>
        {
            foreach (var (key, value) in edit) root[key] = value?.DeepClone();
        })));
        Assert.Equal(RemoteStatus.Unexpected, refused.Message);
        Assert.True(what.Length > 0);
    }

    [Fact]
    public void AMemberTheContractDoesNotNameOrLacksIsRefused()
    {
        Assert.Throws<ContractException>(() => RemoteStatus.Parse(Edited(root => root["surprise"] = true)));
        Assert.Throws<ContractException>(() => RemoteStatus.Parse(Edited(root => root.Remove("firewallRule"))));
        Assert.Throws<ContractException>(() => RemoteStatus.Parse(Edited(root => root["firewallRule"]!["state"] = "fine")));
        Assert.Throws<ContractException>(() => RemoteStatus.Parse(Edited(root => root["firewallRule"]!["extra"] = 1)));
        Assert.Throws<ContractException>(() => RemoteStatus.Parse(Edited(root => root["authAdmission"]!["max_peers"] = "many")));
        Assert.Throws<ContractException>(() => RemoteStatus.Parse(Edited(root => root["enabled"] = null)));
        Assert.Throws<ContractException>(() => RemoteStatus.Parse("{}"));
    }

    [Fact]
    public async Task StatusAndTheCheckAreReadsWithTheirOwnDeadlines()
    {
        var client = Client(new ProcessResult(0, Repository.Fixture("remote-status-ready-windows.json")), out var runner);
        var status = await client.RemoteAsync(QueueCommand.RemoteStatus);
        Assert.True(status.Running);
        Assert.Equal(["status", "--json"], runner.Arguments);
        Assert.Equal(TimeSpan.FromSeconds(8), runner.Timeout);
        Assert.Equal(Path.Combine(directory, "agent-remote.exe"), runner.Executable);
        Assert.Null(runner.Input);
        await client.RemoteAsync(QueueCommand.RemoteStatusChecked);
        Assert.Equal(["status", "--json", "--check-firewall"], runner.Arguments);
        // The check runs PowerShell in Go, which has a minute: this waits for it and no more than the prompt-free read needs.
        Assert.Equal(TimeSpan.FromSeconds(QueueCommand.RemoteCheckSeconds), runner.Timeout);
    }

    [Fact]
    public async Task TurningOnAndOffAreTheMacsCommandsWithTheTimeAPromptNeeds()
    {
        var client = Client(new ProcessResult(0, Repository.Fixture("remote-status-ready-windows.json")), out var runner);
        await client.RemoteAsync(QueueCommand.RemoteEnabled(true));
        Assert.Equal(["enable"], runner.Arguments);
        Assert.Null(runner.Input);
        await client.RemoteAsync(QueueCommand.RemoteEnabled(false));
        Assert.Equal(["disable"], runner.Arguments);
        // Go adds its whole firewall step to its own deadline; the app's limit is the sum, and a Go test ties the number to Go's constants.
        Assert.Equal(TimeSpan.FromSeconds(QueueCommand.RemoteChangeSeconds), runner.Timeout);
        Assert.True(runner.Timeout > TimeSpan.FromSeconds(125) + TimeSpan.FromMinutes(5), runner.Timeout.ToString());
    }

    [Fact]
    public async Task ThePasswordGoesToTheControllerOnStandardInputAndNowhereElse()
    {
        const string password = "correct horse \"battery\" staple ✓";
        var command = QueueCommand.RemoteConfigure(password);
        Assert.Equal(["configure"], command.Arguments);
        using (var input = JsonDocument.Parse(command.Input!))
        {
            Assert.Equal(password, input.RootElement.GetProperty("password").GetString());
            Assert.Single(input.RootElement.EnumerateObject());
        }
        Assert.DoesNotContain(command.Arguments, argument => argument.Contains("correct", StringComparison.Ordinal));
        Assert.Equal(Controller.Remote, command.Controller);
        var client = Client(new ProcessResult(0, Repository.Fixture("remote-status-saved-windows.json")), out var runner);
        var status = await client.RemoteAsync(command);
        Assert.Equal(["configure"], runner.Arguments);
        Assert.Equal(command.Input, runner.Input);
        Assert.True(status.Configured);
        // Not in its description either, whatever happens to be printed of the command.
        Assert.DoesNotContain("correct", command.ToString(), StringComparison.Ordinal);
    }

    [Fact]
    public async Task OnlyGosPasswordRefusalMarksThePasswordField()
    {
        var client = Client(new ProcessResult(125, Repository.Fixture("remote-failure-password.json")), out _);
        var refused = await Assert.ThrowsAsync<ClientException>(() => client.RemoteAsync(QueueCommand.RemoteConfigure("abc")));
        Assert.Equal("Use at least 4 characters. No special characters required.", refused.Message);
        Assert.True(refused.AboutPassword);
        // The declined administrator prompt is a failure of enabling, not of the password.
        client = Client(new ProcessResult(125, Repository.Fixture("remote-failure-declined.json")), out _);
        var declined = await Assert.ThrowsAsync<ClientException>(() => client.RemoteAsync(QueueCommand.RemoteEnabled(true)));
        Assert.StartsWith("Windows Firewall access was declined", declined.Message, StringComparison.Ordinal);
        Assert.False(declined.AboutPassword);
        // A kind Go does not define is not trusted: the output is shown as the raw text it is, and marks nothing.
        client = Client(new ProcessResult(125, "{\"error\":\"x y\",\"kind\":\"port\"}"), out _);
        var other = await Assert.ThrowsAsync<ClientException>(() => client.RemoteAsync(QueueCommand.RemoteConfigure("abcd")));
        Assert.False(other.AboutPassword);
        // Nor does a sentence that only looks like one: Go's sentence is shown as Go wrote it, even where it contains the password's own letters.
        client = Client(new ProcessResult(125, Repository.Fixture("remote-failure-password.json")), out _);
        var echoed = await Assert.ThrowsAsync<ClientException>(() => client.RemoteAsync(QueueCommand.RemoteConfigure("characters")));
        Assert.Equal("Use at least 4 characters. No special characters required.", echoed.Message);
    }

    [Fact]
    public async Task WhatIsNotGosJsonNeverCarriesThePassword()
    {
        const string password = "hunter2-secret";
        foreach (var output in new[] { "agent-remote: cannot save hunter2-secret", "agent-remote: bad input {\"password\":\"hunter2-secret\"}", "oops hunter2-sec", "oops 2-secret" })
        {
            var client = Client(new ProcessResult(125, output), out _);
            var failure = await Assert.ThrowsAsync<ClientException>(() => client.RemoteAsync(QueueCommand.RemoteConfigure(password)));
            foreach (var run in Enumerable.Range(0, password.Length - 3).Select(i => password.Substring(i, 4)))
                Assert.DoesNotContain(run, failure.Message, StringComparison.Ordinal);
            Assert.False(failure.AboutPassword);
        }
        // An answer that is JSON of the wrong shape never carries it either: a parser names what it did not expect.
        var echo = Client(new ProcessResult(0, "{\"hunter2-secret\":1}"), out _);
        var contract = await Assert.ThrowsAsync<ContractException>(() => echo.RemoteAsync(QueueCommand.RemoteConfigure(password)));
        Assert.DoesNotContain("hunter2", contract.Message, StringComparison.Ordinal);
        Assert.DoesNotContain("cret", contract.Message, StringComparison.Ordinal);
    }

    [Fact]
    public void RedactionReplacesTheWholePasswordAndAnyRunOfFourOfIt()
    {
        Assert.Equal("a [redacted] b", PasswordRedaction.Redact("a abcdef b", "abcdef"));
        Assert.Equal("[redacted]", PasswordRedaction.Redact("abcd", "abcdef"));
        Assert.Equal("x [redacted] y", PasswordRedaction.Redact("x bcde y", "abcdef"));
        Assert.Equal("an abc and [redacted]", PasswordRedaction.Redact("an abc and abcd", "abcdef"));
        // A password shorter than four is replaced whole, wherever it stands.
        Assert.Equal("[redacted]-[redacted]", PasswordRedaction.Redact("ab-ab", "ab"));
        Assert.Equal("nothing here", PasswordRedaction.Redact("nothing here", "zzzz"));
        Assert.Equal("keep", PasswordRedaction.Redact("keep", ""));
        // Characters outside the basic plane are one character each.
        Assert.Equal("a [redacted] b", PasswordRedaction.Redact("a 😀😀😀😀 b", "😀😀😀😀😀"));
    }

    [Fact]
    public void RedactionLooksUpOneWindowForEachPositionWhateverTheLengths()
    {
        // Counted, not timed: quadratic work would look up more than one window per position, on any runner.
        foreach (var (textLength, passwordLength) in new[] { (1_000, 4), (1_000, 72), (4_000, 72), (16_000, 72), (16_000, 8) })
        {
            var text = new string('a', textLength) + "b";
            var scrubbed = PasswordRedaction.Redact(text, new string('a', passwordLength), out var lookups);
            Assert.Equal(textLength + 1 - 3, lookups);
            Assert.Equal(PasswordRedaction.Mark + "b", scrubbed);
        }
        // A password shorter than four is one window of its own length.
        PasswordRedaction.Redact(new string('x', 100), "ab", out var shortLookups);
        Assert.Equal(99, shortLookups);
    }

    [Fact]
    public void TheRunnerHandsNoTestModeToAgentRemote()
    {
        string[] testMode = ["AGENT_REMOTE_TEST_MODE", "agent_remote_state", "AGENT_REMOTE_BIND", "AGENT_QUEUE_INSTALL_TEST_MODE"];
        // The environment is a value handed in, not the process's: nothing here is shared with a test running beside it.
        // Paths are built with the host's own rules: a Windows path read by Path.GetFileName on macOS or Linux is one long file name.
        foreach (var executable in new[] { Path.Combine("Program Files", "Agent Queue", "agent-remote.exe"), Path.Combine("x", "AGENT-REMOTE.EXE") })
        {
            var environment = new Dictionary<string, string?>(StringComparer.OrdinalIgnoreCase) { ["PATH"] = "x", ["AGENT_HEAVY_STATE"] = "y", ["AGENT_REMOTES"] = "z" };
            foreach (var name in testMode) environment[name] = "1";
            ProcessRunner.WithoutTestMode(environment, executable);
            Assert.Equal(["AGENT_HEAVY_STATE", "AGENT_REMOTES", "PATH"], environment.Keys.Order(StringComparer.Ordinal).ToArray());
        }
        // Another program keeps its environment whole, whatever it holds.
        var other = new Dictionary<string, string?>(StringComparer.OrdinalIgnoreCase) { ["AGENT_REMOTE_TEST_MODE"] = "1", ["AGENT_QUEUE_INSTALL_TEST_MODE"] = "1" };
        ProcessRunner.WithoutTestMode(other, Path.Combine("x", "agent-heavy.exe"));
        Assert.Equal(2, other.Count);
    }

    [Fact]
    public void TheWayAControllerIsStartedHandsNoTestModeToAgentRemote()
    {
        // The start path itself, over an environment handed in: the same call RunAsync starts every controller with.
        var environment = new Dictionary<string, string?>(StringComparer.OrdinalIgnoreCase) { ["PATH"] = "x", ["AGENT_REMOTE_TEST_MODE"] = "1", ["AGENT_QUEUE_INSTALL_TEST_MODE"] = "1", ["AGENT_HEAVY_STATE"] = "y" };
        var remote = ProcessRunner.StartInfo(Path.Combine("Program Files", "Agent Queue", "agent-remote.exe"), ["status", "--json"], environment);
        Assert.Equal(["AGENT_HEAVY_STATE", "PATH"], remote.Environment.Keys.Order(StringComparer.Ordinal).ToArray());
        Assert.Equal(["status", "--json"], remote.ArgumentList.ToArray());
        Assert.True(remote.RedirectStandardInput && !remote.UseShellExecute && remote.CreateNoWindow);
        // Another program keeps what it was given, and the caller's dictionary is only read.
        var heavy = ProcessRunner.StartInfo(Path.Combine("x", "agent-heavy.exe"), [], environment);
        Assert.Equal(4, heavy.Environment.Count);
        Assert.Equal(4, environment.Count);
    }

    [Fact]
    public void OnlyTheCertificateGoMakesForThisAccountIsShown()
    {
        if (!OperatingSystem.IsWindows()) return;
        const string local = @"C:\Users\someone\AppData\Local";
        var good = local + @"\agent-heavy\state\remote\caddy\pki\authorities\local\root.crt";
        Assert.True(CertificatePath.IsTheCertificate(good, local));
        Assert.True(CertificatePath.IsTheCertificate(good.ToUpperInvariant(), local));
        Assert.True(CertificatePath.IsTheCertificate(local + @"\agent-heavy\state\remote\..\remote\caddy\pki\authorities\local\root.crt", local));
        foreach (var refused in new[]
        {
            "", "root.crt", @"C:\Users\someone\root.crt", @"C:\Users\someone\AppData\Local\agent-heavy\state\remote\caddy\pki\authorities\local\other.crt",
            @"D:\agent-heavy\state\remote\caddy\pki\authorities\local\root.crt", @"\\server\share\agent-heavy\state\remote\caddy\pki\authorities\local\root.crt",
            "//server/share/root.crt", good + "\"", @"C:\Users\someone\AppData\Local\agent-heavy\state\remote\caddy\pki\authorities\local\..\root.crt",
        })
            Assert.False(CertificatePath.IsTheCertificate(refused, local), refused);
        // A Local AppData that is itself a network path only ever matches itself, and is still refused by the UNC rule.
        Assert.False(CertificatePath.IsTheCertificate(@"\\server\share\agent-heavy\state\remote\caddy\pki\authorities\local\root.crt", @"\\server\share"));
    }

    [Fact]
    public void TheSwitchAndItsWordFollowTheMacsRules()
    {
        var session = new PhoneSession();
        Assert.Equal((PhoneWords.Unavailable, Tone.Neutral), PhoneWords.StateWord(session));
        Assert.True(session.BeginRead());
        Assert.Equal((PhoneWords.Loading, Tone.Neutral), PhoneWords.StateWord(session));
        Assert.False(session.BeginRead());
        session.Read(Recorded("off"));
        Assert.Equal((PhoneWords.Off, Tone.Neutral), PhoneWords.StateWord(session));
        Assert.False(session.CanSwitch);
        session.BeginRead();
        session.Read(Recorded("saved"));
        Assert.True(session.CanSwitch);
        session.BeginRead();
        session.Read(Recorded("ready"));
        Assert.Equal((PhoneWords.Running, Tone.Positive), PhoneWords.StateWord(session));
        session.BeginRead();
        session.Read(RemoteStatus.Parse(Edited(root => root["running"] = false)));
        Assert.Equal((PhoneWords.Waiting, Tone.Caution), PhoneWords.StateWord(session));
        session.BeginRead();
        session.Read(Recorded("attention"));
        Assert.Equal((PhoneWords.Attention, Tone.Caution), PhoneWords.StateWord(session));
        session.BeginRead();
        session.Read(Recorded("public"));
        Assert.Equal((PhoneWords.Attention, Tone.Caution), PhoneWords.StateWord(session));
    }

    [Fact]
    public void ASwitchIsOneChangeAtATimeAndGosAnswerIsTold()
    {
        var session = new PhoneSession();
        Assert.Equal(PhoneAsk.Revert, session.Ask(true));
        session.BeginRead();
        session.Read(Recorded("off"));
        // No password saved: it cannot be turned on, and it is already off.
        Assert.Equal(PhoneAsk.Revert, session.Ask(true));
        Assert.Equal(PhoneAsk.Ignore, session.Ask(false));
        session.BeginRead();
        session.Read(Recorded("saved"));
        Assert.Equal(PhoneAsk.Send, session.Ask(true));
        Assert.True(session.ShownEnabled);
        Assert.Equal((PhoneWords.Applying, Tone.Neutral), PhoneWords.StateWord(session));
        // While it is on its way a second change is refused, a poll is dropped and the same position is nothing.
        Assert.Equal(PhoneAsk.Ignore, session.Ask(true));
        Assert.Equal(PhoneAsk.Refuse, session.Ask(false));
        Assert.False(session.BeginRead());
        Assert.False(session.BeginConfigure());
        var events = session.NoticeEvent;
        session.Changed(Recorded("ready"), PhoneWords.Enabled);
        Assert.Equal(PhoneWords.Enabled, session.ShownNotice);
        Assert.Equal(events + 1, session.NoticeEvent);
        Assert.True(session.Status!.Enabled && !session.Pending.HasValue);
        // A failure keeps the status, says why, takes the good news away and is told once.
        Assert.Equal(PhoneAsk.Send, session.Ask(false));
        var told = session.ErrorEvent;
        session.ChangeFailed("The administrator prompt was declined.", aboutPassword: false);
        Assert.Equal("The administrator prompt was declined.", session.EffectiveError);
        Assert.Null(session.ShownNotice);
        Assert.True(session.Status!.Enabled && session.ShownEnabled);
        Assert.Equal(told + 1, session.ErrorEvent);
        Assert.False(session.PasswordMarked);
    }

    [Fact]
    public void TheStatusOwnErrorWinsAndANoticeWaitsForIt()
    {
        var session = new PhoneSession();
        session.BeginRead();
        session.Read(Recorded("attention"));
        Assert.Equal("Remote service is not running", session.EffectiveError);
        session.BeginConfigure();
        session.Changed(Recorded("attention"), PhoneWords.Updated);
        Assert.Null(session.ShownNotice);
        // A controller failure does not hide the service's own, and the service's is not about the password.
        session.ChangeFailed("Use at least 4 characters. No special characters required.", aboutPassword: true);
        Assert.Equal("Remote service is not running", session.EffectiveError);
        Assert.False(session.PasswordMarked);
        session.BeginRead();
        session.Read(Recorded("saved"));
        session.BeginConfigure();
        session.ChangeFailed("Use at least 4 characters. No special characters required.", aboutPassword: true);
        Assert.True(session.PasswordMarked);
        // A new save clears the failure and the mark first, as the Mac does.
        Assert.True(session.BeginConfigure());
        Assert.Null(session.EffectiveError);
        Assert.False(session.PasswordMarked);
    }

    [Fact]
    public void AFailedReadKeepsWhatThePageHadAndSaysWhy()
    {
        var session = new PhoneSession();
        session.BeginRead();
        session.Read(Recorded("ready"));
        session.BeginRead();
        session.ReadFailed("agent-remote did not answer.");
        Assert.True(session.Status!.Running);
        Assert.Equal("agent-remote did not answer.", session.EffectiveError);
        Assert.Equal(PhoneBusy.No, session.Busy);
        session.BeginRead();
        session.Read(Recorded("ready"));
        Assert.Null(session.EffectiveError);
    }

    [Fact]
    public void ASentenceIsToldOncePerEvent()
    {
        var session = new PhoneSession();
        session.BeginRead();
        session.Read(Recorded("ready"));
        var errors = session.ErrorEvent;
        session.BeginRead();
        session.ReadFailed("one");
        session.BeginRead();
        session.ReadFailed("one");
        Assert.Equal(errors + 1, session.ErrorEvent);
        session.BeginRead();
        session.Read(Recorded("ready"));
        session.BeginRead();
        session.ReadFailed("one");
        Assert.Equal(errors + 3, session.ErrorEvent);
    }

    [Fact]
    public void TheFirewallIsShownAsAWarningOnlyWhileAccessIsOnAndTheRuleIsNotKnownRight()
    {
        Assert.False(PhoneWords.FirewallNeedsAttention(null));
        Assert.False(PhoneWords.FirewallNeedsAttention(Recorded("off")));
        Assert.False(PhoneWords.FirewallNeedsAttention(Recorded("saved")));
        Assert.False(PhoneWords.FirewallNeedsAttention(Recorded("ready")));
        Assert.False(PhoneWords.FirewallNeedsAttention(Recorded("unchecked")));
        Assert.True(PhoneWords.FirewallNeedsAttention(Recorded("blocked")));
        Assert.True(PhoneWords.FirewallNeedsAttention(Recorded("changed")));
        Assert.True(PhoneWords.FirewallNeedsAttention(RemoteStatus.Parse(Edited(root => root["firewallRule"]!["state"] = "missing"))));
        Assert.True(PhoneWords.FirewallNeedsAttention(RemoteStatus.Parse(Edited(root => root["firewallRule"]!["state"] = "unreadable"))));
    }

    [Fact]
    public void AnAnswerThatIsNotUnderstoodIsToldInThePagesOwnWordsAndOtherFailuresAsTheyAre()
    {
        Assert.Equal(RemoteStatus.Unexpected, PhoneWords.Failure(new ContractException("The phone access status does not match: x")));
        Assert.Equal("agent-remote did not answer.", PhoneWords.Failure(new ClientException("agent-remote did not answer.")));
    }

    [Fact]
    public void PermissionsSaysOnlyWhatIsKnown()
    {
        Assert.Equal("Agent Queue asks for no permissions itself", PermissionsWords.Title);
        using var copy = JsonDocument.Parse(Repository.Fixture("ui-copy.json"));
        Assert.Equal(PermissionsWords.Title, copy.RootElement.GetProperty("permissionsPage").GetProperty("title").GetString());
        // Nothing before an answer.
        Assert.Equal(new PermissionsWords.Row(PermissionsWords.Checking, Tone.Neutral, ""), PermissionsWords.Firewall(null, true, null));
        Assert.Equal(new PermissionsWords.Row(PermissionsWords.Checking, Tone.Neutral, ""), PermissionsWords.Notifications(null));
        Assert.Equal(PermissionsWords.Unknown, PermissionsWords.Firewall(null, false, "agent-remote did not answer.").Word);
        Assert.Equal("agent-remote did not answer.", PermissionsWords.Firewall(null, false, "agent-remote did not answer.").Text);
        // Go's sentence, as written, with a word for the state it is in.
        foreach (var (state, word, tone) in new[] { ("ready", "Allowed", Tone.Positive), ("saved", "Not needed", Tone.Neutral), ("blocked", "Blocked", Tone.Caution) })
        {
            var status = Recorded(state);
            var row = PermissionsWords.Firewall(status, false, null);
            Assert.Equal((word, tone, status.FirewallRule!.Message), (row.Word, row.Tone, row.Text));
        }
        // Not set up: no rule is needed, and said so. Set up but not looked at: not claimed.
        Assert.Equal("Not needed", PermissionsWords.Firewall(Recorded("off"), false, null).Word);
        Assert.Equal("Not checked", PermissionsWords.Firewall(Recorded("unchecked"), false, null).Word);
        Assert.Equal(PermissionsWords.Checking, PermissionsWords.Firewall(Recorded("unchecked"), true, null).Word);
        // A read on its way claims nothing, whatever was known before it: the old word is not shown while the new one is awaited.
        Assert.Equal(new PermissionsWords.Row(PermissionsWords.Checking, Tone.Neutral, ""), PermissionsWords.Firewall(Recorded("ready"), true, null));
        Assert.Equal("Changed", PermissionsWords.Firewall(Recorded("changed"), false, null).Word);
        Assert.Equal(Tone.Caution, PermissionsWords.Firewall(Recorded("changed"), false, null).Tone);
        var leftover = RemoteStatus.Parse(Edited(root => { root["enabled"] = false; root["running"] = false; }));
        Assert.Equal(("Rule remains", Tone.Caution), (PermissionsWords.Firewall(leftover, false, null).Word, PermissionsWords.Firewall(leftover, false, null).Tone));
        var absent = RemoteStatus.Parse(Edited(root => root["firewallRule"]!["state"] = "missing"));
        Assert.Equal(("Not allowed", Tone.Caution), (PermissionsWords.Firewall(absent, false, null).Word, PermissionsWords.Firewall(absent, false, null).Tone));
        var unreadable = RemoteStatus.Parse(Edited(root => root["firewallRule"]!["state"] = "unreadable"));
        Assert.Equal(PermissionsWords.Unknown, PermissionsWords.Firewall(unreadable, false, null).Word);
        // Every answer Windows can give about notifications has a word, and a sentence that names the setting where it is Windows'.
        foreach (var answer in Enum.GetValues<NotificationAnswer>())
        {
            var row = PermissionsWords.Notifications(answer);
            Assert.NotEmpty(row.Word);
            Assert.NotEmpty(row.Text);
        }
        Assert.Equal(Tone.Positive, PermissionsWords.Notifications(NotificationAnswer.Available).Tone);
        Assert.Equal(Tone.Caution, PermissionsWords.Notifications(NotificationAnswer.OffForApp).Tone);
        Assert.Equal(Tone.Neutral, PermissionsWords.Notifications(NotificationAnswer.Unknown).Tone);
        Assert.Equal("ms-settings:notifications", PermissionsWords.Uri(SettingsLink.Notifications));
        Assert.Equal("ms-settings:windowsdefender", PermissionsWords.Uri(SettingsLink.WindowsSecurity));
    }
}
