using System.Text.Json;
using System.Text.RegularExpressions;
using AgentQueue.Core.Shell;
using Microsoft.Win32;

namespace AgentQueue.Core.Tests;

/// <summary>A fact that needs the Windows registry; elsewhere it is reported as skipped, not as passed.</summary>
public sealed class FactOnWindowsAttribute : FactAttribute
{
    public FactOnWindowsAttribute()
    {
        if (!OperatingSystem.IsWindows()) Skip = "Needs the Windows registry; the hosted Windows app tests run it.";
    }
}

/// <summary>
/// Start at sign-in: what the registry says is what is shown (<see cref="LoginItem"/>), in the Mac's words with "sign in" for "log in"
/// (<see cref="LoginWords"/>, <c>loginPage</c> in <c>ui-copy.json</c>), and the installer's script removes the same value it is written under.
/// </summary>
public class LoginItemTests
{
    private const string Exe = @"C:\Apps\Agent Queue\AgentQueue.exe";
    private const string Quoted = "\"" + Exe + "\" --background";
    private static readonly byte[] Allowed = [2, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0], AllowedByTheUser = [6, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0], TurnedOff = [3, 0, 0, 0, 1, 2, 3, 4, 5, 6, 7, 8];

    private sealed class FakeRegistry : ILoginRegistry
    {
        public string? Run { get; set; }
        public byte[]? Approval { get; set; }
        public string? Installed { get; set; } = @"C:\Apps\Agent Queue\";
        public List<string> Writes { get; } = [];
        public string? FailWith { get; set; }

        private void Guard()
        {
            if (FailWith is not null) throw new LoginItemException(FailWith);
        }

        public string? ReadRun(string name)
        {
            Guard();
            Assert.Equal("AgentQueue", name);
            return Run;
        }

        public void WriteRun(string name, string command)
        {
            Guard();
            Writes.Add($"{name}={command}");
            Run = command;
        }

        public void DeleteRun(string name)
        {
            Guard();
            Writes.Add($"delete {name}");
            Run = null;
        }

        public byte[]? ReadApproval(string name) => Approval;

        public string? InstallLocation() => Installed;
    }

    private static string[] Pick(JsonElement page, params string[] keys) => keys.Select(key => page.GetProperty(key).GetString()!).ToArray();

    private static void Same(IEnumerable<string> expected, IEnumerable<string> actual) => Assert.Equal(expected, actual);

    [Fact]
    public void TheLoginCopyIsTheSharedCopy()
    {
        using var copy = JsonDocument.Parse(Repository.Fixture("ui-copy.json"));
        var page = copy.RootElement.GetProperty("loginPage");
        Same(Pick(page, "title", "switch", "enabled", "notRegistered", "notFound", "reading", "caption", "changeFailed"),
            [LoginWords.Title, LoginWords.Switch, LoginWords.Enabled, LoginWords.NotRegistered, LoginWords.NotFound, LoginWords.Reading, LoginWords.Caption, LoginWords.ChangeFailed]);
    }

    [Fact]
    public void WindowsSaysSignInWhereTheMacSaysLogIn()
    {
        Assert.Equal("Sign-in", LoginWords.SignIn(LoginWords.Title));
        Assert.Equal("Open Agent Queue at sign-in", LoginWords.SignIn(LoginWords.Switch));
        Assert.Equal("Agent Queue opens when you sign in.", LoginWords.SignIn(LoginWords.Enabled));
        Assert.Equal("Agent Queue does not open at sign-in. Setup and updates leave it off.", LoginWords.SignIn(LoginWords.NotRegistered));
        Assert.Equal("This copy of Agent Queue cannot be a sign-in item. Open the installed app to change it.", LoginWords.SignIn(LoginWords.NotFound));
        Assert.Equal("Reading the sign-in item…", LoginWords.SignIn(LoginWords.Reading));
        Assert.Equal("Could not change the sign-in item. Access is denied.", LoginWords.ChangeFailure("Access is denied."));
        // The caption has neither word and stays the Mac's.
        Assert.Equal(LoginWords.Caption, LoginWords.SignIn(LoginWords.Caption));
    }

    [Fact]
    public void NoSentenceTheWindowsPageShowsSaysLogInOrLoginOrTheMac()
    {
        var shown = new List<string> { LoginWords.SignIn(LoginWords.Title), LoginWords.SignIn(LoginWords.Switch), LoginWords.SignIn(LoginWords.Caption), LoginWords.For(null), LoginWords.OpenStartupApps,
            LoginWords.ChangeFailure("x"), LoginWords.UnreadableBecause("x") };
        foreach (var kind in Enum.GetValues<LoginKind>()) shown.Add(LoginWords.For(new LoginState(kind, true, null)));
        foreach (var sentence in shown)
        {
            Assert.DoesNotContain("log in", sentence, StringComparison.OrdinalIgnoreCase);
            Assert.DoesNotContain("login", sentence, StringComparison.OrdinalIgnoreCase);
            Assert.DoesNotContain("Mac", sentence, StringComparison.Ordinal);
        }
        // The words for what the Mac has no sentence for say where the user's choice lives.
        Assert.Contains("Startup apps", LoginWords.TurnedOff, StringComparison.Ordinal);
        Assert.Equal("ms-settings:startupapps", LoginWords.StartupAppsUri);
    }

    [Fact]
    public void AnEntryThatIsNotThereIsOffAndTheSwitchWorksOnlyForTheInstalledCopy()
    {
        var registry = new FakeRegistry();
        Assert.Equal(new LoginState(LoginKind.NotRegistered, true, null), new LoginItem(registry, Exe).Read());
        registry.Installed = null;
        Assert.Equal(new LoginState(LoginKind.NotInstalled, false, null), new LoginItem(registry, Exe).Read());
        // Another place than the installer's is not the installed copy either.
        registry.Installed = @"C:\Apps\Other\";
        Assert.Equal(LoginKind.NotInstalled, new LoginItem(registry, Exe).Read().Kind);
    }

    [Theory]
    [InlineData(@"C:\Apps\Agent Queue\")]
    [InlineData(@"C:\Apps\Agent Queue")]
    [InlineData(@"c:\apps\agent queue\")]
    [InlineData("C:/Apps/Agent Queue/")]
    public void TheInstallLocationIsComparedAsWindowsDoes(string location)
    {
        var registry = new FakeRegistry { Installed = location };
        Assert.Equal(LoginKind.NotRegistered, new LoginItem(registry, Exe).Read().Kind);
    }

    [Theory]
    [InlineData("")]
    [InlineData(@"C:\Apps\")]
    [InlineData(@"C:\Apps\Agent Queue\sub\")]
    [InlineData(@"C:\Apps\Agent Queue 2\")]
    public void AnyOtherInstallLocationIsNotThisCopy(string location)
    {
        var registry = new FakeRegistry { Installed = location };
        Assert.Equal(LoginKind.NotInstalled, new LoginItem(registry, Exe).Read().Kind);
    }

    [Fact]
    public void TheEntryThatStartsThisCopyWithoutAWindowIsOn()
    {
        var registry = new FakeRegistry { Run = Quoted };
        Assert.Equal(new LoginState(LoginKind.Enabled, true, Quoted), new LoginItem(registry, Exe).Read());
        // Windows compares paths without case.
        registry.Run = Quoted.ToUpperInvariant();
        Assert.Equal(LoginKind.Enabled, new LoginItem(registry, Exe).Read().Kind);
        // A copy that is not the installed one can still see, and remove, the entry that starts it.
        registry.Run = Quoted;
        registry.Installed = null;
        Assert.Equal(new LoginState(LoginKind.Enabled, true, Quoted), new LoginItem(registry, Exe).Read());
    }

    [Theory]
    [InlineData(@"""C:\Apps\Other\AgentQueue.exe"" --background")]
    [InlineData(@"""C:\Apps\Agent Queue\AgentQueue.exe""")]
    [InlineData(@"C:\Apps\Agent Queue\AgentQueue.exe --background")]
    [InlineData("")]
    public void AnEntryThatStartsSomethingElseIsOffAndIsSaidSo(string command)
    {
        var registry = new FakeRegistry { Run = command };
        Assert.Equal(new LoginState(LoginKind.Different, true, command), new LoginItem(registry, Exe).Read());
        // Not the installed copy's to touch.
        registry.Installed = null;
        Assert.Equal(new LoginState(LoginKind.NotInstalled, false, command), new LoginItem(registry, Exe).Read());
    }

    [Fact]
    public void WhatTheUserChoseInStartupAppsIsReadAndNeverRewritten()
    {
        var registry = new FakeRegistry { Run = Quoted };
        var item = new LoginItem(registry, Exe);
        foreach (var allowed in new byte[]?[] { null, [], Allowed, AllowedByTheUser })
        {
            registry.Approval = allowed;
            Assert.Equal(LoginKind.Enabled, item.Read().Kind);
        }
        foreach (var off in new byte[][] { TurnedOff, [1], [3] })
        {
            registry.Approval = off;
            Assert.Equal(new LoginState(LoginKind.TurnedOffInStartupApps, false, Quoted), item.Read());
        }
        // The user's off applies to whatever is in the entry, not only to ours, and the switch cannot be used.
        registry.Run = @"""C:\Apps\Other\AgentQueue.exe""";
        Assert.Equal(new LoginState(LoginKind.TurnedOffInStartupApps, false, registry.Run), item.Read());
        // A choice for an entry that is not there says nothing.
        registry.Run = null;
        Assert.Equal(LoginKind.NotRegistered, item.Read().Kind);
        Assert.Empty(registry.Writes);
    }

    [Fact]
    public void TurningItOnWritesTheQuotedInstalledExecutableWithTheBackgroundFlagAndNothingElse()
    {
        var registry = new FakeRegistry { Run = @"""C:\Apps\Other\AgentQueue.exe""" };
        var item = new LoginItem(registry, Exe);
        item.Enable();
        Assert.Equal(["AgentQueue=" + Quoted], registry.Writes);
        Assert.Equal("\"C:\\Apps\\Agent Queue\\AgentQueue.exe\" --background", item.Command);
        Assert.Equal(LoginKind.Enabled, item.Read().Kind);
        item.Disable();
        item.Disable();
        Assert.Equal(["AgentQueue=" + Quoted, "delete AgentQueue", "delete AgentQueue"], registry.Writes);
        Assert.Equal(LoginKind.NotRegistered, item.Read().Kind);
    }

    [Fact]
    public void ACopyThatIsNotInstalledWritesNothing()
    {
        var registry = new FakeRegistry { Installed = null };
        var failure = Assert.Throws<LoginItemException>(() => new LoginItem(registry, Exe).Enable());
        Assert.Equal("This copy of Agent Queue cannot be a sign-in item. Open the installed app to change it.", failure.Message);
        Assert.Empty(registry.Writes);
    }

    [Fact]
    public void ARegistryThatCannotBeUsedSaysWhy()
    {
        var registry = new FakeRegistry { FailWith = "Access to the registry key is denied." };
        var item = new LoginItem(registry, Exe);
        Assert.Equal("Access to the registry key is denied.", Assert.Throws<LoginItemException>(item.Read).Message);
        Assert.Equal("Access to the registry key is denied.", Assert.Throws<LoginItemException>(item.Enable).Message);
        Assert.Equal("Access to the registry key is denied.", Assert.Throws<LoginItemException>(item.Disable).Message);
    }

    // The installer's script and the app agree on what is installed and what is written: the same AppId (so the uninstall key's
    // InstallLocation is where the app looks), the same value name and the same Run key, which the uninstaller cleans.
    [Fact]
    public void TheInstallerScriptAndTheAppAgree()
    {
        var script = File.ReadAllText(Path.Combine(Repository.Root, "windows", "installer", "AgentQueue.iss"));
        var id = Regex.Match(script, @"^AppId=\{(\{[0-9A-F-]+\})", RegexOptions.Multiline).Groups[1].Value;
        Assert.Equal(LoginItem.InstallerAppId, id);
        Assert.Equal(@"Software\Microsoft\Windows\CurrentVersion\Uninstall\" + LoginItem.InstallerAppId + "_is1", LoginItem.UninstallKeyPath);
        Assert.Equal(@"Software\Microsoft\Windows\CurrentVersion\Run", LoginItem.RunKeyPath);
        Assert.Equal(@"Software\Microsoft\Windows\CurrentVersion\Explorer\StartupApproved\Run", LoginItem.ApprovedKeyPath);
        Assert.Matches(@"RegDeleteValue\(HKEY_CURRENT_USER, 'Software\\Microsoft\\Windows\\CurrentVersion\\Run', '" + LoginItem.ValueName + "'\\)", script);
        Assert.Contains("--background", LoginItem.Background, StringComparison.Ordinal);
    }

    // The real registry, in a temporary subkey of the current user's hive: never the real Run key.
    [FactOnWindows]
    public void TheRealRegistryRoundTripsInATemporarySubkey()
    {
        if (!OperatingSystem.IsWindows()) return;
        var root = @"Software\AgentQueueTests\" + Guid.NewGuid().ToString("N");
        var registry = new WindowsLoginRegistry(root + @"\Run", root + @"\StartupApproved\Run", root + @"\Uninstall\Agent Queue");
        try
        {
            Assert.Null(registry.ReadRun("AgentQueue"));
            Assert.Null(registry.ReadApproval("AgentQueue"));
            Assert.Null(registry.InstallLocation());
            registry.DeleteRun("AgentQueue"); // nothing to remove is not an error

            using (var uninstall = Registry.CurrentUser.CreateSubKey(root + @"\Uninstall\Agent Queue")) uninstall.SetValue("InstallLocation", @"C:\Apps\Agent Queue\", RegistryValueKind.String);
            var item = new LoginItem(registry, Exe);
            Assert.Equal(LoginKind.NotRegistered, item.Read().Kind);

            item.Enable();
            Assert.Equal(Quoted, registry.ReadRun("AgentQueue"));
            Assert.Equal(RegistryValueKind.String, KindOf(root + @"\Run", "AgentQueue"));
            Assert.Equal(LoginKind.Enabled, item.Read().Kind);

            // The user's off in Startup apps is a binary value beside the Run key; it is read and never written.
            using (var approved = Registry.CurrentUser.CreateSubKey(root + @"\StartupApproved\Run")) approved.SetValue("AgentQueue", TurnedOff, RegistryValueKind.Binary);
            Assert.Equal(TurnedOff, registry.ReadApproval("AgentQueue"));
            Assert.Equal(LoginKind.TurnedOffInStartupApps, item.Read().Kind);
            Assert.Equal(TurnedOff, registry.ReadApproval("AgentQueue"));

            // Another program's value of the same name, not text: present, and not ours.
            using (var run = Registry.CurrentUser.CreateSubKey(root + @"\Run")) run.SetValue("AgentQueue", 7, RegistryValueKind.DWord);
            Assert.Equal("", registry.ReadRun("AgentQueue"));

            item.Disable();
            Assert.Null(registry.ReadRun("AgentQueue"));
            Assert.Equal(LoginKind.NotRegistered, item.Read().Kind);
            using var other = Registry.CurrentUser.CreateSubKey(root + @"\Run");
            other.SetValue("Somebody else", "x", RegistryValueKind.String);
            item.Disable();
            Assert.Equal("x", other.GetValue("Somebody else"));
        }
        finally
        {
            // Only this test's own subkey: another run or test under Software\AgentQueueTests is none of its business.
            Registry.CurrentUser.DeleteSubKeyTree(root, throwOnMissingSubKey: false);
        }
    }

    private static RegistryValueKind KindOf(string path, string name)
    {
        if (!OperatingSystem.IsWindows()) throw new PlatformNotSupportedException();
        using var key = Registry.CurrentUser.OpenSubKey(path)!;
        return key.GetValueKind(name);
    }
}
