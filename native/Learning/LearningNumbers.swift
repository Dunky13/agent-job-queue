import Foundation

/// The decimal sign a person writes in the corrections fields: what numbers are shown with (a comma where their region uses one, a point for any other) and any other
/// single sign their region uses, which they may type and which is read as a decimal point. Nothing else is a sign, so "1,5" and "1.5" mean the same on every Mac.
struct LearningDecimalSign: Equatable, Sendable {
    var shown: String
    var also: Character?

    static let point = LearningDecimalSign(shown: ".", also: nil)
    static let comma = LearningDecimalSign(shown: ",", also: nil)

    init(shown: String, also: Character? = nil) {
        self.shown = shown
        self.also = also
    }

    init(_ locale: Locale) {
        let own = locale.decimalSeparator ?? "."
        shown = own == "," ? "," : "."
        if own.count == 1, let sign = own.first, sign != ".", sign != ",", !sign.isNumber, !sign.isWhitespace { also = sign } else { also = nil }
    }
}

/// The numbers of the corrections fields, without a guess (Linux and Windows do the same: `learning_change.rs`, `LearningNumbers.cs`). A number is read from what was typed
/// and never from a locale's idea of it: only digits and one decimal sign, a point or a comma, are taken. A separator followed by exactly three digits after a whole part of
/// one to three digits that is not zero can mean a thousand as well as a fraction ("1,024", "12.288"), so it is refused with a hint and never read either way ("0,125" and
/// "1,5" are fractions). What is shown follows the person's decimal sign (a Dutch person is shown a comma), and is never a text this parser refuses: a fraction of exactly three
/// digits after a whole part that is not zero gets a fourth ("1.125" is shown "1.1250"). An untouched field is not read at all: the page sends the controller's exact number back.
enum LearningNumbers {
    enum Result: Equatable {
        case blank
        case value(Double)
        /// Not a positive number: the controller's own sentence for the field says so.
        case invalid
        /// Could be a thousand as well as a fraction: the text says how to write each.
        case ambiguous
    }

    static let ambiguousHint = "‘{}’ could mean a thousand or a fraction. Write a thousand as {}, and the fraction with another digit, as {}."

    // "1,024" or "12.288": one to three digits, a separator and exactly three digits (a whole part of four digits or more, or none but zeros, cannot).
    private static func couldBeAThousand(_ text: String) -> Bool {
        guard let at = text.firstIndex(where: { $0 == "." || $0 == "," }) else { return false }
        let whole = text[..<at].drop { $0 == "0" }
        return text[text.index(after: at)...].count == 3 && (1...3).contains(whole.count)
    }

    // "9.31e-10" as "0.000000000931". Only for numbers below a billionth, which Swift always writes with an exponent.
    private static func plain(_ value: Double) -> String {
        let parts = "\(value)".split(separator: "e")
        guard parts.count == 2, let exponent = Int(parts[1]) else { return String(format: "%.30f", value) }
        let digits = parts[0].replacingOccurrences(of: ".", with: "")
        let wholeDigits = parts[0].split(separator: ".").first?.count ?? 1
        return "0." + String(repeating: "0", count: max(0, -(wholeDigits + exponent))) + digits
    }

    /// A number as a field holds it: no grouping, no exponent, at most twelve decimals, in the person's decimal sign, and never a text `parse` refuses.
    static func text(_ value: Double, sign: LearningDecimalSign) -> String {
        func trim(_ text: String) -> String {
            guard text.contains(".") else { return text }
            var trimmed = Substring(text)
            while trimmed.last == "0" { trimmed.removeLast() }
            if trimmed.last == "." { trimmed.removeLast() }
            return String(trimmed)
        }
        var text = trim(String(format: "%.12f", value))
        // Smaller than twelve decimals can say: Swift's shortest text that reads back as the same number, written out, never an exponent.
        if value > 0, value < 0.000_000_001 { text = plain(value) }
        if couldBeAThousand(text) { text += "0" }
        return text.replacingOccurrences(of: ".", with: sign.shown)
    }

    // What was typed with the person's own other sign is the same text with a point.
    private static func typed(_ text: String, _ sign: LearningDecimalSign) -> String {
        let trimmed = text.trimmingCharacters(in: .whitespacesAndNewlines)
        guard let also = sign.also else { return trimmed }
        return trimmed.replacingOccurrences(of: String(also), with: ".")
    }

    /// A number typed in a field: blank is automatic. A value is positive and finite.
    static func parse(_ text: String, sign: LearningDecimalSign) -> Result {
        let trimmed = typed(text, sign)
        if trimmed.isEmpty { return .blank }
        let separators = trimmed.filter { $0 == "." || $0 == "," }.count
        guard trimmed.allSatisfy({ ($0.isASCII && $0.isNumber) || $0 == "." || $0 == "," }), separators <= 1, trimmed.contains(where: { $0.isASCII && $0.isNumber }) else { return .invalid }
        if couldBeAThousand(trimmed) { return .ambiguous }
        guard let value = Double(trimmed.replacingOccurrences(of: ",", with: ".")), value.isFinite, value > 0 else { return .invalid }
        return .value(value)
    }

    /// What a number that could be read two ways says: how to write a thousand and how to write the fraction, in the person's decimal sign.
    static func hint(_ typedText: String, sign: LearningDecimalSign) -> String {
        let text = typed(typedText, sign)
        let thousand = String(text.filter { $0.isASCII && $0.isNumber })
        let fraction = text.replacingOccurrences(of: ".", with: sign.shown).replacingOccurrences(of: ",", with: sign.shown) + "0"
        var filled = ambiguousHint
        for part in [text, thousand, fraction] {
            if let hole = filled.range(of: "{}") { filled.replaceSubrange(hole, with: part) }
        }
        return filled
    }

    /// The unit's new text for the memory field: an untouched field is the stored number in the new unit, a number the person typed is converted as it is; text that is not a
    /// number is left as it is (nil). The stored number is exact, never the text that showed it.
    static func switchUnit(storedBytes: Int64?, text: String, from: Double, to: Double, sign: LearningDecimalSign) -> String? {
        func shown(_ unit: Double) -> String? { storedBytes.map { Self.text(Double($0) / unit, sign: sign) } }
        if let untouched = shown(from), text.trimmingCharacters(in: .whitespacesAndNewlines) == untouched { return shown(to) }
        guard case .value(let value) = parse(text, sign: sign) else { return nil }
        return Self.text(value * from / to, sign: sign)
    }
}
