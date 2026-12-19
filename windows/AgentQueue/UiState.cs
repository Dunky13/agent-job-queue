namespace AgentQueue;

/// <summary>
/// The app's own small, non-secret state, kept apart from the queue's state: the controllers own that. One file
/// per fact, so a missing file means "not yet" and nothing needs parsing.
/// </summary>
internal static class UiState
{
    private static string Marker(string name) =>
        Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData), "AgentQueue", "app", name);

    public static bool Has(string name) => File.Exists(Marker(name));

    public static void Set(string name)
    {
        var path = Marker(name);
        Directory.CreateDirectory(Path.GetDirectoryName(path)!);
        File.WriteAllText(path, "");
    }
}
