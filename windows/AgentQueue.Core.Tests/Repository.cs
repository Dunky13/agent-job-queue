namespace AgentQueue.Core.Tests;

/// <summary>Finds the checkout the tests run in, so they read the same fixtures the Swift and dashboard tests read.</summary>
internal static class Repository
{
    public static string Root { get; } = Find();

    public static string Fixture(string name) => File.ReadAllText(Path.Combine(Root, "native", "tests", "fixtures", name));

    private static string Find()
    {
        for (var dir = new DirectoryInfo(AppContext.BaseDirectory); dir is not null; dir = dir.Parent)
        {
            if (File.Exists(Path.Combine(dir.FullName, "design", "tokens.json"))) return dir.FullName;
        }
        throw new InvalidOperationException("The repository root (design/tokens.json) is not above the test binaries.");
    }
}
