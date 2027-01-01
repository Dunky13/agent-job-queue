using System.Text;
using System.Text.Json;
using AgentQueue.Core.Contract;

namespace AgentQueue.Core.Updates;

/// <summary>What the updater keeps between runs: the person's choice, when it last asked, the newest build it told them about, and an update it started.</summary>
/// <param name="Automatic">Whether the person allowed automatic checks. Off until they do (the Mac's consent).</param>
/// <param name="LastChecked">When the last check was attempted, UTC.</param>
/// <param name="NotifiedBuild">The newest build a notification was sent for; a build is announced once.</param>
/// <param name="PendingBuild">The build an update was started for (0 for none): the next start finds it installed, or says it did not finish.</param>
public sealed record UpdateSettings(bool Automatic, DateTimeOffset? LastChecked, int NotifiedBuild, int PendingBuild, string? PendingVersion)
{
    public static UpdateSettings Default { get; } = new(false, null, 0, 0, null);
}

public interface IUpdateStore
{
    /// <summary>The kept settings. A missing, unreadable, oversize or unrecognised file is the defaults, which means checks off.</summary>
    UpdateSettings Load();

    /// <summary>Writes them or throws <see cref="IOException"/>; never a half-written file.</summary>
    void Save(UpdateSettings settings);
}

/// <summary>The settings in one small private file, read strictly and replaced atomically.</summary>
public sealed class FileUpdateStore(string path) : IUpdateStore
{
    private const int Limit = 4096;

    private sealed class Stored
    {
        public required bool Automatic { get; init; }
        public string? LastChecked { get; init; }
        public required int NotifiedBuild { get; init; }
        public required int PendingBuild { get; init; }
        public string? PendingVersion { get; init; }
    }

    public UpdateSettings Load()
    {
        try
        {
            using var file = new FileStream(path, FileMode.Open, FileAccess.Read, FileShare.ReadWrite | FileShare.Delete);
            if (file.Length > Limit) return UpdateSettings.Default;
            var stored = StrictJson.Parse<Stored>(Encoding.UTF8.GetString(new BinaryReader(file).ReadBytes((int)file.Length)), "update settings");
            DateTimeOffset? checkedAt = null;
            if (stored.LastChecked is not null)
            {
                if (!DateTimeOffset.TryParse(stored.LastChecked, System.Globalization.CultureInfo.InvariantCulture, System.Globalization.DateTimeStyles.AssumeUniversal | System.Globalization.DateTimeStyles.AdjustToUniversal, out var parsed)) return UpdateSettings.Default;
                checkedAt = parsed;
            }
            if (stored.NotifiedBuild < 0 || stored.PendingBuild < 0 || (stored.PendingVersion is not null && !UpdateFormats.IsVersion(stored.PendingVersion))) return UpdateSettings.Default;
            return new UpdateSettings(stored.Automatic, checkedAt, stored.NotifiedBuild, stored.PendingBuild, stored.PendingVersion);
        }
        catch (Exception error) when (error is IOException or UnauthorizedAccessException or ContractException or DecoderFallbackException or ArgumentException)
        {
            return UpdateSettings.Default;
        }
    }

    public void Save(UpdateSettings settings)
    {
        var directory = Path.GetDirectoryName(path)!;
        Directory.CreateDirectory(directory);
        var body = JsonSerializer.Serialize(new
        {
            automatic = settings.Automatic,
            lastChecked = settings.LastChecked?.UtcDateTime.ToString("O", System.Globalization.CultureInfo.InvariantCulture),
            notifiedBuild = settings.NotifiedBuild,
            pendingBuild = settings.PendingBuild,
            pendingVersion = settings.PendingVersion,
        });
        var temporary = Path.Combine(directory, "updates." + Guid.NewGuid().ToString("N") + ".tmp");
        try
        {
            File.WriteAllText(temporary, body, new UTF8Encoding(encoderShouldEmitUTF8Identifier: false));
            File.Move(temporary, path, overwrite: true);
        }
        finally
        {
            File.Delete(temporary);
        }
    }
}
