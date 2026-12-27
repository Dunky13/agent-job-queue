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
        AllowDuplicateProperties = false,
        AllowTrailingCommas = false,
        ReadCommentHandling = JsonCommentHandling.Disallow,
        NumberHandling = JsonNumberHandling.Strict,
        Converters = { new StrictEnumConverterFactory() },
    };

    public static T Parse<T>(string json, string what) where T : class
    {
        try
        {
            // The deserializer does not apply nullable annotations to the elements of a list, so a null in one would reach the shell as a null object.
            using (var document = JsonDocument.Parse(json)) RejectNullElements(document.RootElement, what);
            return JsonSerializer.Deserialize<T>(json, Options)
                ?? throw new ContractException($"The {what} was empty.");
        }
        catch (JsonException error)
        {
            throw new ContractException($"The {what} does not match the queue contract: {error.Message}", error);
        }
    }

    private static void RejectNullElements(JsonElement element, string what)
    {
        switch (element.ValueKind)
        {
            case JsonValueKind.Array:
                foreach (var item in element.EnumerateArray())
                {
                    if (item.ValueKind == JsonValueKind.Null) throw new ContractException($"The {what} does not match the queue contract: a list holds a null.");
                    RejectNullElements(item, what);
                }
                break;
            case JsonValueKind.Object:
                foreach (var member in element.EnumerateObject()) RejectNullElements(member.Value, what);
                break;
        }
    }
}

/// <summary>The wire value of a contract enum: the camelCase name <see cref="StrictEnumConverterFactory"/> reads, so a shell matches Go's own values and not C# names.</summary>
public static class WireValue
{
    public static string Wire<T>(this T value) where T : struct, Enum => JsonNamingPolicy.CamelCase.ConvertName(value.ToString());
}

/// <summary>Reads an enum from its exact camelCase name. Integers, other cases and unknown names are refused.</summary>
public sealed class StrictEnumConverterFactory : JsonConverterFactory
{
    public override bool CanConvert(Type typeToConvert) => typeToConvert.IsEnum;

    public override JsonConverter CreateConverter(Type typeToConvert, JsonSerializerOptions options) =>
        (JsonConverter)Activator.CreateInstance(typeof(StrictEnumConverter<>).MakeGenericType(typeToConvert))!;

    private sealed class StrictEnumConverter<T> : JsonConverter<T> where T : struct, Enum
    {
        private static readonly Dictionary<string, T> Names = Enum.GetValues<T>().ToDictionary(v => JsonNamingPolicy.CamelCase.ConvertName(v.ToString()), v => v);

        public override T Read(ref Utf8JsonReader reader, Type typeToConvert, JsonSerializerOptions options)
        {
            if (reader.TokenType != JsonTokenType.String) throw new JsonException($"Expected one of {string.Join(", ", Names.Keys)} for {typeof(T).Name}.");
            var text = reader.GetString()!;
            return Names.TryGetValue(text, out var value) ? value : throw new JsonException($"\"{text}\" is not a {typeof(T).Name}; the contract defines {string.Join(", ", Names.Keys)}.");
        }

        public override void Write(Utf8JsonWriter writer, T value, JsonSerializerOptions options) =>
            writer.WriteStringValue(JsonNamingPolicy.CamelCase.ConvertName(value.ToString()));
    }
}
