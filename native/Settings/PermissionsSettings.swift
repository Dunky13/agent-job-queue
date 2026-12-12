import SwiftUI

/// Why macOS may ask about Agent Queue when a queued command reaches protected data.
struct PermissionsSettings: View {
    let desktop: QueueDesktop

    var body: some View {
        PageScroll {
            Card(title: "Agent Queue asks for no permissions itself") {
                Text("Queued commands run as Agent Queue's child processes, so when one of them opens your Documents, Desktop or Downloads folder, a removable or network volume, or controls another app, macOS asks whether Agent Queue may do that. The prompt names the folder or app the command wanted. Allow it if you expect that command to need it.")
                    .foregroundStyle(Theme.secondary).fixedSize(horizontal: false, vertical: true)
                Button("Open Privacy & Security Settings") {
                    if let url = URL(string: "x-apple.systempreferences:com.apple.preference.security?Privacy") { desktop(.open(url)) }
                }
            }
        }
    }
}
