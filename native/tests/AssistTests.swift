@testable import AgentQueueCore
import Foundation

private let fixtures = URL(fileURLWithPath: #filePath).deletingLastPathComponent().appendingPathComponent("fixtures")

private func fixture<T: Decodable>(_ name: String, as type: T.Type) throws -> T {
    try JSONDecoder().decode(type, from: Data(contentsOf: fixtures.appendingPathComponent(name)))
}

/// A private fake harness script; the tests never run a real one.
private func script(_ directory: URL, _ name: String, _ body: String) throws -> String {
    let url = directory.appendingPathComponent(name)
    try ("#!/bin/sh\n" + body + "\n").write(to: url, atomically: true, encoding: .utf8)
    try FileManager.default.setAttributes([.posixPermissions: 0o700], ofItemAtPath: url.path)
    return url.path
}

private func failure(_ body: () async throws -> Data) async -> String? {
    do { _ = try await body(); return nil } catch { return error.localizedDescription }
}

private struct Payload: Decodable {
    let revision: Int
    let targetId: String?
    let family: String?
    let label: String?
    let feature: String?
    let pin: String?
}

@MainActor
private final class Recorder {
    var calls: [QueueClient.Command] = []
    var answer = Data(#"```json{"version":1,"summary":"s","suggestions":[]}```"#.utf8)
}

@main
struct AssistTests {
    static func main() async throws {
        let prepared = try fixture("assist-prepared.json", as: AssistPrepared.self)
        let result = try fixture("assist-result.json", as: AssistResult.self)
        try checkDecoding(prepared, result)
        try checkApply(prepared, result)
        try await checkHarness()
        try await checkStore(prepared)
        print("Assist tests passed")
    }

    static func checkDecoding(_ prepared: AssistPrepared, _ result: AssistResult) throws {
        try check(prepared.preset && prepared.runner == "claude" && prepared.command.first == "/usr/local/bin/claude", "prepared command")
        try check(prepared.command.contains("--tools") && prepared.command[prepared.command.firstIndex(of: "--tools")! + 1].isEmpty, "the no-tools flag decodes")
        try check(prepared.groups.count == 3 && prepared.workloads["w1"]?.group == "g1", "short id maps decode")
        try check(prepared.prompt.contains("\"group-1\"") && !prepared.prompt.contains("LABELSECRET"), "the prompt is pseudonymised")
        try check(result.version == 1 && result.suggestions.map(\.kind) == ["merge", "split", "label", "limit", "headroom", "note", "pin"], "suggestion kinds decode")
        try check(result.suggestions[4].memoryPercent == 25 && result.suggestions[4].cpuPercent == 15 && result.suggestions[1].workload == "w1", "suggestion fields decode")
        // An unknown kind decodes, but maps to no operation.
        let unknown = try JSONDecoder().decode(AssistSuggestion.self, from: Data(#"{"kind":"shell","title":"T","rationale":"R"}"#.utf8))
        try check((try? AssistApply.commands(unknown, prepared: prepared, revision: 1)) == nil, "an unknown kind applies nothing")
    }

    static func checkApply(_ prepared: AssistPrepared, _ result: AssistResult) throws {
        let revision = prepared.revision
        func payload(_ command: QueueClient.Command) throws -> Payload { try JSONDecoder().decode(Payload.self, from: command.input ?? Data()) }
        let g1 = prepared.groups["g1"]!, g2 = prepared.groups["g2"]!, g3 = prepared.groups["g3"]!
        let merge = try AssistApply.commands(result.suggestions[0], prepared: prepared, revision: revision)
        let mergePayload = try payload(merge[0])
        try check(merge.count == 1 && merge[0].arguments == ["profiles", "merge", g1.id, "--json"] && mergePayload.targetId == g2.id
              && mergePayload.revision == revision, "merge maps to profiles merge into the second group")
        let split = try AssistApply.commands(result.suggestions[1], prepared: prepared, revision: revision)
        let splitPayload = try payload(split[0])
        try check(split[0].arguments == ["profiles", "split", g1.id, "--json"] && splitPayload.family == prepared.workloads["w1"]!.family,
              "split maps to profiles split with the workload's family")
        let label = try AssistApply.commands(result.suggestions[2], prepared: prepared, revision: revision)
        let edit = try JSONSerialization.jsonObject(with: label[0].input ?? Data()) as? [String: Any]
        try check(label[0].arguments == ["profiles", "edit", g3.id, "--json"] && edit?["label"] as? String == "Go tests"
              && edit?.keys.sorted() == ["cpuFloorCores", "label", "memoryFloorBytes", "revision"] && edit?["memoryFloorBytes"] is NSNull,
              "label maps to profiles edit and keeps the floors, explicitly null")
        let limit = try AssistApply.commands(result.suggestions[3], prepared: prepared, revision: revision)
        try check(limit == [.limit(2)], "limit maps to agent-heavy limit")
        let headroom = try AssistApply.commands(result.suggestions[4], prepared: prepared, revision: revision)
        try check(headroom == [.init(arguments: ["settings", "set", "headroom.memory", "25", "--json"]), .init(arguments: ["settings", "set", "headroom.cpu", "15", "--json"])],
              "headroom maps to settings set for each given percent")
        try check((try? AssistApply.commands(result.suggestions[5], prepared: prepared, revision: revision)) == nil, "a note applies nothing")
        // A pseudonymised feature maps back to the real one before it is pinned.
        let real = prepared.features["script:script-1"]!
        let pin = try AssistApply.commands(result.suggestions[6], prepared: prepared, revision: revision)
        let pinPayload = try payload(pin[0])
        try check(pin.count == 1 && pin[0].arguments == ["profiles", "significance", g1.id, "--json"] && pinPayload.revision == revision
              && pinPayload.feature == real && pinPayload.pin == "significant", "pin maps to profiles significance")
        try check(try AssistApply.effect(result.suggestions[6], prepared: prepared) == "Pin \(real) as significant for ‘\(g1.label)’ (\(g1.project))",
              "pin effect names the real feature")
        var verdict = result.suggestions[6]
        verdict.pin = "sometimes"
        try check((try? AssistApply.commands(verdict, prepared: prepared, revision: revision)) == nil, "an unknown pin applies nothing")
        // The card says what changes in the report's real names, never the harness's title.
        let effects = result.suggestions.map { try? AssistApply.effect($0, prepared: prepared) }
        let w1 = prepared.workloads["w1"]!.label
        try check(effects[0] == "Merge ‘\(g1.label)’ (\(g1.project)) into ‘\(g2.label)’ (\(g2.project))", "merge effect: \(effects[0] ?? "nil")")
        try check(effects[1] == "Split ‘\(w1)’ out of ‘\(g1.label)’ (\(g1.project))", "split effect: \(effects[1] ?? "nil")")
        try check(effects[2] == "Rename ‘\(g3.label)’ (\(g3.project)) to ‘Go tests’", "label effect: \(effects[2] ?? "nil")")
        try check(effects[3] == "Limit 3 → 2" && effects[4] == "Headroom memory 20% → 25%, CPU 10% → 15%" && effects[5] == nil && effects[6] != nil, "settings effects: \(effects)")
        try check(AssistApply.confirmation(result.suggestions[0], prepared: prepared)?.action == "Share learning"
              && AssistApply.confirmation(result.suggestions[1], prepared: prepared)?.message.contains(w1) == true
              && AssistApply.confirmation(result.suggestions[2], prepared: prepared) == nil, "merge and split confirm as in Learning")
        var unknown = result.suggestions[0]
        unknown.groups = ["g1", "g99"]
        try check((try? AssistApply.commands(unknown, prepared: prepared, revision: revision)) == nil, "an id outside the report applies nothing")
        var elsewhere = result.suggestions[1]
        elsewhere.groups = ["g2"]
        try check((try? AssistApply.commands(elsewhere, prepared: prepared, revision: revision)) == nil, "a workload of another group applies nothing")
    }

    static func checkHarness() async throws {
        let directory = try AssistHarness.privateDirectory()
        defer { try? FileManager.default.removeItem(at: directory) }
        let marker = directory.appendingPathComponent("marker")
        let environment = ["HOME": directory.path, "USER": "tester", "AGENT_HEAVY_STATE": "/leak", "SECRET_TOKEN": "leak"]
        // The prompt arrives on stdin; the working directory is new and empty; only allowlisted variables pass.
        let echo = try script(directory, "echo-harness",
            #"printf 'pwd=%s\n' "$(ls -A | wc -l | tr -d ' ')"; env | sort; cat"#)
        let output = String(decoding: try await AssistHarness.run(AssistRun(command: [echo, "$(touch \(marker.path))"], prompt: Data("the prompt".utf8)),
                                                                timeout: 10, environment: environment), as: UTF8.self)
        try check(output.hasPrefix("pwd=0\n") && output.hasSuffix("the prompt"), "the harness gets the prompt on stdin in an empty directory: \(output)")
        try check(output.contains("USER=tester") && !output.contains("SECRET_TOKEN") && !output.contains("AGENT_HEAVY_STATE"), "the environment is the allowlist: \(output)")
        try check(output.contains("PATH=\(directory.path):/usr/bin:/bin:/usr/sbin:/sbin"), "PATH starts with the harness directory")
        try check(!FileManager.default.fileExists(atPath: marker.path), "an argument is never run by a shell")
        // Each slow harness records its shell's pid and its background child's. The shell writes `-done` and the child writes
        // `-child-done` only if they outlive their own 30 s sleep. A stop must have ended both (a signal to the shell alone
        // leaves the child running, holding the output pipe, until its natural end, which writes `-child-done`) and neither
        // may have reached its natural end, whatever the machine's speed. The child is adopted and reaped asynchronously, so
        // its end is polled for up to 10 s, far below the 30 s it lives if nothing stopped it. The child's end is checked
        // before its marker, so a child that outlived the stop has written it by then. The pid file is written last, so its
        // existence means both pids are recorded.
        func processEnded(_ file: String) async throws -> Bool {
            let deadline = ProcessInfo.processInfo.systemUptime + 10
            guard let text = try? String(contentsOf: directory.appendingPathComponent(file), encoding: .utf8), let pid = Int32(text) else { return false }
            while kill(pid, 0) == 0 || errno != ESRCH {
                guard ProcessInfo.processInfo.systemUptime < deadline else { return false }
                try await Task.sleep(for: .milliseconds(50))
            }
            return true
        }
        func stopped(_ name: String) async throws -> Bool {
            let shellEnded = try await processEnded(name + "-pid"), childEnded = try await processEnded(name + "-child")
            return shellEnded && childEnded && !FileManager.default.fileExists(atPath: directory.appendingPathComponent(name + "-done").path)
                && !FileManager.default.fileExists(atPath: directory.appendingPathComponent(name + "-child-done").path)
        }
        func record(_ name: String, _ value: String) -> String {
            "printf '%s' \(value) > '\(directory.path)/\(name).tmp' && mv '\(directory.path)/\(name).tmp' '\(directory.path)/\(name)'"
        }
        func slowBody(_ name: String, _ prefix: String = "", output: String = "") -> String {
            "\(prefix){ sleep 30; : > '\(directory.path)/\(name)-child-done'; } & \(record(name + "-child", "$!")); \(record(name + "-pid", "$$")); \(output)sleep 30; : > '\(directory.path)/\(name)-done'"
        }
        // The harness timeout only has to outlast launching the script on a loaded machine, so the pids exist when it fires.
        let slow = try script(directory, "slow-harness", slowBody("slow-harness"))
        let timeout = await failure { try await AssistHarness.run(AssistRun(command: [slow], prompt: Data()), timeout: 5, environment: environment) }
        let slowStopped = try await stopped("slow-harness")
        try check(timeout?.contains("did not answer") == true && slowStopped, "a timeout stops the harness and its children: \(timeout ?? "none")")
        // 17 full 64 KiB chunks cross the 1 MiB limit exactly on a read boundary: the harness's reader returns only when a full chunk
        // or EOF arrives, so a total just over the limit would be noticed only at the natural end. It then stalls with its output
        // open, so only the overflow stop can end it before its 30 s sleeps do. The 600 s deadline is a backstop for a true hang,
        // not part of the check: a missing stop fails by name at the natural end, not at the deadline.
        let big = try script(directory, "big-harness", slowBody("big-harness", "", output: "head -c 1114112 /dev/zero; "))
        let overflow = await failure { try await AssistHarness.run(AssistRun(command: [big], prompt: Data()), timeout: 600, environment: environment) }
        let bigStopped = try await stopped("big-harness")
        try check(overflow?.contains("1 MiB") == true && bigStopped, "oversized output stops the harness and its children: \(overflow ?? "none")")
        let failing = try script(directory, "failing-harness", "echo 'not logged in' >&2; exit 3")
        let failed = await failure { try await AssistHarness.run(AssistRun(command: [failing], prompt: Data()), timeout: 10, environment: environment) }
        try check(failed?.contains("status 3") == true && failed?.contains("not logged in") == true, "a failure shows its stderr: \(failed ?? "none")")
        let relative = await failure { try await AssistHarness.run(AssistRun(command: ["claude"], prompt: Data()), timeout: 10, environment: environment) }
        try check(relative != nil, "a relative executable is refused")
        // Stopping a run kills it.
        let stoppable = try script(directory, "stoppable-harness", slowBody("stoppable-harness"))
        let task = Task { try await AssistHarness.run(AssistRun(command: [stoppable], prompt: Data()), timeout: 60, environment: environment) }
        let launchDeadline = ProcessInfo.processInfo.systemUptime + 5
        while !FileManager.default.fileExists(atPath: directory.appendingPathComponent("stoppable-harness-pid").path) {
            guard ProcessInfo.processInfo.systemUptime < launchDeadline else { throw ClientError.message("The stoppable harness did not launch") }
            try await Task.sleep(for: .milliseconds(5))
        }
        task.cancel()
        let stopFailure = await failure { try await task.value }
        let stoppableStopped = try await stopped("stoppable-harness")
        try check(stopFailure != nil && stoppableStopped, "a stopped run ends and leaves no child behind")
        // A harness that closes its output and keeps running still meets the deadline.
        let quiet = try script(directory, "quiet-harness", slowBody("quiet-harness", "exec >&- 2>&-; "))
        let silent = await failure { try await AssistHarness.run(AssistRun(command: [quiet], prompt: Data()), timeout: 5, environment: environment) }
        let quietStopped = try await stopped("quiet-harness")
        try check(silent?.contains("did not answer") == true && quietStopped, "a closed-output harness is stopped at the deadline: \(silent ?? "none")")
        try check(AssistHarness.display(["/bin/h", "-p", "", "a b", "it's", "$(x)", "--x=y"]) == #"/bin/h -p '' 'a b' 'it'\''s' '$(x)' --x=y"#, "command display quotes unambiguously")
    }

    @MainActor
    static func checkStore(_ prepared: AssistPrepared) async throws {
        let encodedPrepared = try JSONEncoder().encode(prepared)
        let recorder = Recorder()
        let parsed = Data(#"{"version":1,"summary":"Share learning.","suggestions":[{"kind":"merge","title":"Share","rationale":"Alike.","groups":["g1","g2"]},{"kind":"label","title":"Rename","rationale":"Clearer.","groups":["g2"],"label":"Go tests"}]}"#.utf8)
        let revision = prepared.revision
        let store = AssistStore(command: { command in
            await MainActor.run { recorder.calls.append(command) }
            switch command.arguments.prefix(2) {
            case ["assist", "prepare"]: return encodedPrepared
            case ["assist", "parse"]:
                let text = try String(contentsOfFile: command.arguments[2], encoding: .utf8)
                guard text.contains("```json") else { throw ClientError.message("The answer is not the suggestion JSON") }
                return parsed
            case ["profiles", "merge"]: return Data(#"{"revision":\#(revision + 1)}"#.utf8)
            default: return Data(#"{"revision":\#(revision + 5)}"#.utf8)
            }
        }, harness: { run in
            await MainActor.run { recorder.calls.append(.init(arguments: ["harness"] + run.command)) }
            try check(String(decoding: run.prompt, as: UTF8.self) == prepared.prompt, "the harness gets exactly the shown text")
            return await MainActor.run { recorder.answer }
        })
        func settle() async { for _ in 0..<200 where store.phase != .idle { try? await Task.sleep(for: .milliseconds(10)) } }
        store.open()
        await settle()
        try check(store.prepared == prepared && recorder.calls.last?.arguments == ["assist", "prepare", "--json"], "opening prepares a pseudonymised report")
        try check(!recorder.calls.contains { $0.arguments.first == "harness" }, "nothing is sent before Send")
        store.setIncludeNames(true)
        await settle()
        try check(recorder.calls.last?.arguments == ["assist", "prepare", "--runner", "claude", "--names", "--json"], "the names toggle prepares again")
        store.send()
        await settle()
        try check(recorder.calls.contains { $0.arguments == ["harness"] + prepared.command }, "Send runs exactly the shown command")
        try check(store.result?.suggestions.count == 2 && store.error == nil, "a valid answer shows suggestions: \(store.error ?? "")")
        store.apply(0)
        await settle()
        store.apply(1)
        await settle()
        let edits = recorder.calls.filter { $0.arguments.first == "profiles" }
        let second = try JSONDecoder().decode(Payload.self, from: edits.last?.input ?? Data())
        try check(store.outcomes[0] == "Applied." && store.outcomes[1] == "Applied." && second.revision == revision + 1,
              "a second apply uses the revision this sheet's own change produced")
        store.apply(0)
        await settle()
        try check(recorder.calls.filter { $0.arguments.first == "profiles" }.count == 2, "a suggestion applies once")
        recorder.answer = Data("<script>rm -rf ~</script>".utf8)
        store.send()
        await settle()
        try check(store.result == nil && store.error?.contains("nothing can be applied") == true && store.rawOutput == "<script>rm -rf ~</script>",
              "an invalid answer is an error with its raw start as plain text")
    }
}
