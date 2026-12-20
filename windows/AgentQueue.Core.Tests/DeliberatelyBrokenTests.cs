namespace AgentQueue.Core.Tests;

public class DeliberatelyBrokenTests
{
    [Fact]
    public void ThisTestIsBroken() => Assert.Equal(3, 1 + 1);
}
