import Foundation
import Synchronization

struct TestFailure: Error {
    let message: String
}

let passedChecks = Atomic<Int>(0)

/// Prints the outcome line and stops the suite on a failure.
func check(_ passed: Bool, _ name: String) throws {
    FileHandle.standardOutput.write(Data("\(passed ? "PASS" : "FAIL") \(name)\n".utf8))
    guard passed else { throw TestFailure(message: name) }
    passedChecks.add(1, ordering: .relaxed)
}
