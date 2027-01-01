using System.Text.RegularExpressions;
using AgentQueue.Core.Shell;

namespace AgentQueue.Core.Tests;

public class ProblemReportTests
{
    private static readonly ProblemReport Here = new("1.2.3", "42", "Microsoft Windows 10.0.26100 (X64)", "Contoso Book 5");
    private static readonly DateTimeOffset Now = new(2027, 1, 1, 12, 0, 0, TimeSpan.Zero);

    // A made-up identity, planted in the message, a path, an argument, an inner message, a line that looks like a frame and a handled line.
    private static readonly string[] Planted = ["jdoe", "JDOE-PC", "Users", "FAKESERIAL01", "ghp_plantedtoken123", "secretjob", "example.invalid"];

    private static string Entry(string stamp, string type = "System.InvalidOperationException") => $"""
        {stamp} (version 1.2.0 build 41) {type}: job 'npm run secretjob' of jdoe on JDOE-PC failed, token ghp_plantedtoken123
           at jdoe.secretjob()
         ---> System.IO.IOException: C:\Users\jdoe\FAKESERIAL01 https://example.invalid
           at System.IO.File.Open(String path) in C:\Users\jdoe\File.cs:line 9
           --- End of inner exception stack trace ---
           at AgentQueue.Pages.QueuePage.Apply(Snapshot jdoe) in C:\Users\jdoe\src\QueuePage.cs:line 12
           at AgentQueue.Fault.<Run>d__9.MoveNext()

        """;

    private const string Older = "2026-12-31T08:00:00.0000000+00:00", Newer = "2027-01-01T09:30:00.0000000+00:00";

    [Fact]
    public void NothingPlantedInTheLogReachesWhatLeaves()
    {
        var (crash, marker) = CrashLog.Newest(Entry(Newer), null, Now);
        Assert.NotNull(crash);
        Assert.Equal(Newer, marker);
        Assert.Equal(["System.InvalidOperationException", "System.IO.IOException"], crash.Types);
        Assert.Equal(["System.IO.File.Open", "AgentQueue.Pages.QueuePage.Apply", "AgentQueue.Fault.<Run>d__9.MoveNext"], crash.Frames);
        var link = crash.Environment(Here).Url($"Crash: {crash.Signature}", crash.Signature, crash.Summary(Here), "Agent Queue quit unexpectedly.");
        var everything = string.Join("\n", crash.Summary(Here), crash.FullReport(Here), Uri.UnescapeDataString(link.AbsoluteUri));
        foreach (var secret in Planted) Assert.DoesNotContain(secret, everything, StringComparison.OrdinalIgnoreCase);
        // The crashed build, not the one running now.
        Assert.Contains("AgentQueue 1.2.0 (build 41)", everything, StringComparison.Ordinal);
        Assert.Equal("System.IO.IOException > AgentQueue.Pages.QueuePage.Apply > AgentQueue.Fault.<Run>d__9.MoveNext", crash.Signature);
    }

    [Fact]
    public void TheNewestCrashIsOfferedOnce()
    {
        var log = Entry(Older) + Entry(Newer, "System.NullReferenceException");
        var (crash, marker) = CrashLog.Newest(log, null, Now);
        Assert.Equal("System.NullReferenceException", crash!.Types[0]);
        Assert.Null(CrashLog.Newest(log, marker, Now).Offer);
        // A crash written after the marker is new, whatever the clock said when it was written.
        var later = log + Entry("2026-01-01T00:00:00.0000000+00:00", "System.ArgumentException");
        Assert.Equal("System.ArgumentException", CrashLog.Newest(later, marker, Now).Offer!.Types[0]);
    }

    [Fact]
    public void LinesAboutWhatWasHandledAndOldOrUnreadableEntriesAreNoCrash()
    {
        var handled = $"{Newer} (handled) System.InvalidOperationException: a flyout could not be built\n{Newer} (handled) Quit: Exit failed\n";
        Assert.Equal((null, Newer), CrashLog.Newest(handled, null, Now));
        Assert.Equal("System.InvalidOperationException", CrashLog.Newest(Entry(Older) + handled, null, Now).Offer!.Types[0]);
        Assert.Null(CrashLog.Newest(Entry("2026-12-01T00:00:00.0000000+00:00"), null, Now).Offer);
        Assert.Null(CrashLog.Newest(Entry(Newer, "jdoe.SecretException"), null, Now).Offer);
        Assert.Equal((null, "kept"), CrashLog.Newest("", "kept", Now));
    }

    [Fact]
    public void TheLinkStaysShortAndTheReportUnderGitHubsLimit()
    {
        var frames = string.Concat(Enumerable.Range(0, 3000).Select(i => $"   at AgentQueue.Deep.Frame{i}()\n"));
        var crash = CrashLog.Newest($"{Newer} System.StackOverflowException: deep\n{frames}", null, Now).Offer!;
        Assert.Equal(CrashEntry.MaximumReportCharacters, crash.FullReport(Here).Length);
        var link = Here.Url(new string('é', 400), crash.Signature, new string('é', 20_000), "What happened");
        Assert.InRange(link.AbsoluteUri.Length, 1000, ProblemReport.MaximumUrlLength);
        Assert.Contains("%5Btruncated%5D", link.AbsoluteUri, StringComparison.Ordinal);
    }

    // The form is shared with the Mac: every field either link fills is a field of the form, and the operating system's is not named for one platform.
    [Fact]
    public void BothAppsLinksFillTheFormsFields()
    {
        var form = File.ReadAllText(Path.Combine(Repository.Root, ".github", "ISSUE_TEMPLATE", "problem.yml"));
        var ids = Regex.Matches(form, @"^\s+id: (\w+)\r?$", RegexOptions.Multiline).Select(m => m.Groups[1].Value).ToList();
        var link = Here.Url("t", "s", "x", "w").Query.TrimStart('?').Split('&').Select(f => f.Split('=')[0]).ToList();
        Assert.Equal(["template", "title", .. ids], link);
        var mac = File.ReadAllText(Path.Combine(Repository.Root, "native", "Reporting", "ProblemReport.swift"));
        foreach (var id in ids) Assert.Contains($"(\"{id}\", ", mac, StringComparison.Ordinal);
        Assert.Contains("label: Operating system version", form, StringComparison.Ordinal);
    }
}
