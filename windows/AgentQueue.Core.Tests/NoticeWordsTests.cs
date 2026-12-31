using AgentQueue.Core.Shell;

namespace AgentQueue.Core.Tests;

public sealed class NoticeWordsTests
{
    [Fact]
    public void AChangesSentenceStaysFiveSecondsAsOnTheMac()
    {
        Assert.Equal(TimeSpan.FromSeconds(5), NoticeWords.Lifetime);
        Assert.Contains("Task.sleep(for: .seconds(5))", File.ReadAllText(Path.Combine(Repository.Root, "native", "Queue", "QueueSection.swift")));
    }

    [Fact]
    public void NoCloseButtonIsNamedLikeTheWindowsOwn()
    {
        Assert.DoesNotContain("Close", NoticeWords.DismissNotice);
        Assert.DoesNotContain("Close", NoticeWords.DismissOverflowHint);
        Assert.NotEqual(NoticeWords.DismissNotice, NoticeWords.DismissOverflowHint);
    }
}
