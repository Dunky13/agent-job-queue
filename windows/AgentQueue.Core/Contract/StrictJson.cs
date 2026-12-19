using System.Text.Json;
using System.Text.Json.Serialization;

namespace AgentQueue.Core.Contract;

/// <summary>A controller answer that does not match the contract; shown to the operator, never repaired.</summary>
public sealed class ContractException(string message, Exception? inner = null) : Exception(message, inner);

/// <summary>
/// Parses controller JSON at the boundary. It mirrors the strict Swift decoder and the dashboard's Zod schema:
/// a member the contract does not name is an error, a required member must be present, a null never fills a
/// non-nullable member, and member names match exactly (no case folding).
/// </summary>
public static class StrictJson
{
    public static readonly JsonSerializerOptions Options = new()
    {
        PropertyNameCaseInsensitive = false,
        PropertyNamingPolicy = JsonNamingPolicy.CamelCase,
        UnmappedMemberHandling = JsonUnmappedMemberHandling.Disallow,
        RespectNullableAnnotations = true,
        RespectRequiredConstructorParameters = true,
        AllowTrailingCommas = false,
        ReadCommentHandling = JsonCommentHandling.Disallow,
        NumberHandling = JsonNumberHandling.Strict,
    };

    public static T Parse<T>(string json, string what) where T : class
    {
        try
        {
            return JsonSerializer.Deserialize<T>(json, Options)
                ?? throw new ContractException($"The {what} was empty.");
        }
        catch (JsonException error)
        {
            throw new ContractException($"The {what} does not match the queue contract: {error.Message}", error);
        }
    }
}
