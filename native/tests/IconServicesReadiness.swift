import Foundation

// Fails when the IconServices agent never answers, before any graphical test depends on it.
@main
struct IconServicesReadiness {
    static func main() async {
        let seconds = CommandLine.arguments.dropFirst().first.flatMap { Int($0) } ?? 300
        do {
            let elapsed = try await warmIconServices(seconds: seconds)
            print(String(format: "IconServices answered in %.1f s", elapsed))
        } catch {
            FileHandle.standardError.write(Data("\(error.localizedDescription)\n".utf8))
            exit(1)
        }
    }
}
