using System.Runtime.CompilerServices;
using System.Runtime.InteropServices;
using System.Text.RegularExpressions;
using AgentQueue.Core.Shell;

namespace AgentQueue.Core.Tests
{

public class ProblemReportTests
{
    private static readonly ProblemReport Here = new("1.2.3", "42", "Microsoft Windows 10.0.26100 (X64)", "Contoso Book 5");
    private static readonly DateTimeOffset Now = new(2027, 1, 1, 12, 0, 0, TimeSpan.Zero);

    // A made-up identity, planted where an exception carries free text: messages that look like types and frames, and data.
    private static readonly string[] Planted = ["jdoe", "JDOE-PC", "Users", "FAKESERIAL01", "ghp_plantedtoken123", "secretjob", "example.invalid", "laptop"];

    private const string FreeText = """
        job 'npm run secretjob' of jdoe on JDOE-PC, token ghp_plantedtoken123 FAKESERIAL01
           at Microsoft.jdoe.secretjob()
         ---> System.Net.jdoe.laptop.Exception: C:\Users\jdoe https://example.invalid
        """;

    // Named by its base: a nested type's name is not copied.
    private sealed class WrongThread() : COMException(FreeText, unchecked((int)0x8001010E));

    [MethodImpl(MethodImplOptions.NoInlining)]
    private static async Task RunAsync()
    {
        await Task.Yield();
        try
        {
            ((Action)(() => throw new WrongThread()))();
        }
        catch (COMException inner)
        {
            throw new InvalidOperationException(FreeText, inner);
        }
    }

    private static async Task<Exception> ThrownAsync()
    {
        try
        {
            await RunAsync();
        }
        catch (InvalidOperationException error)
        {
            return error;
        }
        throw new InvalidOperationException("Nothing was thrown.");
    }

    private static string Line(DateTimeOffset at, Exception error) => CrashLog.Line(at, "1.2.0", "41", error) + "\n";

    // From a thrown, nested, async exception through the writer and the reader to what leaves.
    [Fact]
    public async Task AThrownExceptionBecomesAReportWithNothingFromItsMessages()
    {
        var (crash, marker) = CrashLog.Newest(Line(Now.AddHours(-1), await ThrownAsync()), null, Now);
        Assert.NotNull(crash);
        Assert.NotNull(marker);
        Assert.Equal(["System.InvalidOperationException (0x80131509)", "System.Runtime.InteropServices.COMException (0x8001010E)"], crash.Types);
        Assert.Contains(crash.Frames, f => Regex.IsMatch(f, @"^AgentQueue\.Core\.Tests\.ProblemReportTests\.<RunAsync>d__\d+\.MoveNext$"));
        var link = crash.Environment(Here).Url($"Crash: {crash.Signature}", crash.Signature, crash.Summary(Here), "Agent Queue quit unexpectedly.");
        var everything = string.Join("\n", crash.Summary(Here), crash.FullReport(Here), Uri.UnescapeDataString(link.AbsoluteUri));
        foreach (var secret in Planted) Assert.DoesNotContain(secret, everything, StringComparison.OrdinalIgnoreCase);
        Assert.Contains("AgentQueue 1.2.0 (build 41)", everything, StringComparison.Ordinal);
        // The names are whole in the fenced clipboard text and the code-spanned signature; the signature has no ordinals.
        var full = crash.FullReport(Here);
        Assert.StartsWith("```text\n", full, StringComparison.Ordinal);
        Assert.EndsWith("\n```", full, StringComparison.Ordinal);
        Assert.Contains("<RunAsync>d__", full, StringComparison.Ordinal);
        Assert.DoesNotContain("<", crash.Signature, StringComparison.Ordinal);
        Assert.Contains(".RunAsync", crash.Signature, StringComparison.Ordinal);
        Assert.Contains($"signature={Uri.EscapeDataString($"`` {crash.Signature} ``")}", link.AbsoluteUri, StringComparison.Ordinal);
    }

    [Fact]
    public void EveryCauseOfAnAggregateIsNamedAndAForeignTypeByItsBase()
    {
        var error = new AggregateException(new ArgumentException("a"), new jdoe.Foreign.SecretException());
        var crash = CrashLog.Newest(Line(Now, error), null, Now).Offer!;
        Assert.Equal(["System.AggregateException", "System.ArgumentException", "System.Exception"], crash.Types.Select(t => t.Split(' ')[0]));
    }

    private static string Record(string at, string type = "System.InvalidOperationException", string frames = "\"AgentQueue.Fault.<Run>d__9.MoveNext\"") =>
        $$"""{"At":"{{at}}","Version":"1.2.0","Build":"41","Types":["{{type}}"],"Frames":[{{frames}}]}""" + "\n";

    private const string Older = "2026-12-31T08:00:00.0000000+00:00", Newer = "2027-01-01T09:30:00.0000000+00:00";

    [Fact]
    public void TheNewestCrashIsOfferedOnce()
    {
        var log = Record(Older) + Record(Newer, "System.NullReferenceException");
        var (crash, marker) = CrashLog.Newest(log, null, Now);
        Assert.Equal("System.NullReferenceException", crash!.Types[0]);
        Assert.Equal("System.NullReferenceException > AgentQueue.Fault.Run", crash.Signature);
        Assert.Null(CrashLog.Newest(log, marker, Now).Offer);
        // A crash written after the marker is new, whatever the clock said when it was written.
        var later = log + Record("2026-01-01T00:00:00.0000000+00:00", "System.ArgumentException");
        Assert.Equal("System.ArgumentException", CrashLog.Newest(later, marker, Now).Offer!.Types[0]);
    }

    [Fact]
    public void TornOldOrEditedLinesAreNoCrashAndWidenNothing()
    {
        Assert.Equal((null, "kept"), CrashLog.Newest("", "kept", Now));
        Assert.Equal("System.InvalidOperationException", CrashLog.Newest("rames\":[]}\n" + Record(Older) + "{\"At\":", null, Now).Offer!.Types[0]);
        Assert.Null(CrashLog.Newest(Record("2026-12-01T00:00:00.0000000+00:00"), null, Now).Offer);
        Assert.Null(CrashLog.Newest(Record(Newer, "jdoe.SecretException"), null, Now).Offer);
        var edited = CrashLog.Newest(Record(Newer, frames: "\"C:\\\\Users\\\\jdoe\", \"System.Ok\\n\", null"), null, Now).Offer!;
        Assert.Empty(edited.Frames);
    }

    [Fact]
    public void ACrashThatNamesNoBuildIsNotGivenTheRunningOne()
    {
        var crash = CrashLog.Newest($$"""{"At":"{{Newer}}","Types":["System.Exception"]}""", null, Now).Offer!;
        Assert.Contains("AgentQueue unknown (build unknown)", crash.Summary(Here), StringComparison.Ordinal);
    }

    [Theory]
    [InlineData(1, 500)] // the signature alone is too long
    [InlineData(20_000, 100)]
    public void TheLinkStaysUnderTwoThousandAndSaysWhatItLeftOut(int summary, int signature)
    {
        var link = Here.Url(new string('é', 400), new string('é', signature), new string('é', summary), "What happened", "[the rest is on your clipboard]");
        Assert.InRange(link.AbsoluteUri.Length, 1, ProblemReport.MaximumUrlLength);
        Assert.Contains(Uri.EscapeDataString("[the rest is on your clipboard]"), link.AbsoluteUri, StringComparison.Ordinal);
    }

    [Fact]
    public void AReportStaysUnderGitHubsLimit()
    {
        var crash = new CrashEntry("1", "1", ["System.StackOverflowException"], [.. Enumerable.Range(0, 3000).Select(i => $"AgentQueue.Deep.Frame{i}")]);
        var full = crash.FullReport(Here);
        Assert.Equal(CrashEntry.MaximumReportCharacters, full.Length);
        Assert.EndsWith("\n```", full, StringComparison.Ordinal);
    }

    [Fact]
    public void OnlyThisProjectsIssueFormIsOpened()
    {
        Assert.True(ProblemReport.IsForm(Here.Url()));
        foreach (var other in new[] { "https://example.invalid/?x", ProblemReport.IssuesUrl, ProblemReport.IssuesUrl + ".evil?x", "file:///C:/x" })
            Assert.False(ProblemReport.IsForm(new Uri(other)));
        Assert.Equal("Contoso Book", ProblemReport.Clean(" Contoso\r\n Book\0 "));
        Assert.Equal("unknown", ProblemReport.Clean("\t"));
        Assert.Equal(100, ProblemReport.Clean(new string('x', 400)).Length);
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
}

namespace jdoe.Foreign
{
    internal sealed class SecretException : Exception;
}
