import SwiftUI
import UserNotifications

struct SettingsView: View {
    @Environment(AppModel.self) private var model
    @Environment(\.openURL) private var openURL
    @Environment(\.scenePhase) private var scenePhase
    @State private var notificationsBlocked = false
    @State private var confirmingSignOut = false

    /// Who's on the server's allowlist. Static for now; the server has no endpoint for it.
    private static let people = ["Nathan", "Katherine"]

    var body: some View {
        Form {
            Section {
                HStack(spacing: 14) {
                    Text(String((model.me?.user.name ?? "?").prefix(1)))
                        .font(Theme.heading(.title2))
                        .foregroundStyle(.white)
                        .frame(width: 52, height: 52)
                        .background(Theme.accent, in: Circle())
                        .accessibilityHidden(true)
                    VStack(alignment: .leading, spacing: 2) {
                        Text(model.me?.user.name.nonEmpty ?? "Signed in")
                            .font(Theme.heading(.title3))
                            .foregroundStyle(Theme.ink)
                        Text("Signed in with Apple").font(.subheadline).foregroundStyle(Theme.secondary)
                    }
                }
                .padding(.vertical, 4)
            }

            Section {
                if notificationsBlocked {
                    VStack(alignment: .leading, spacing: 8) {
                        Text("Notifications are off for Frames in iOS Settings.")
                        Button("Open Settings") {
                            if let url = URL(string: UIApplication.openNotificationSettingsURLString) { openURL(url) }
                        }
                    }
                    .padding(.vertical, 4)
                }
                notifyToggle("Touched", hint: "Someone taps the screen", \.touched)
                notifyToggle("Picked up or moved", hint: "Frames with a motion sensor", \.moved)
                notifyToggle("Offline", hint: "Unplugged or off Wi-Fi for 5 minutes", \.offline)
            } header: {
                Text("Notify me when a frame is")
            } footer: {
                Text("Notifications show the photo that was on screen.")
            }
            .disabled(model.me == nil)

            Section {
                ForEach(Self.people, id: \.self) { person in
                    LabeledContent(person, value: isMe(person) ? "You" : "Apple ID")
                }
            } header: {
                Text("Who can sign in")
            } footer: {
                Text("Only invited Apple accounts can sign in. Everyone here shares the same frames and albums.")
            }

            Section {
                Button("Sign out", role: .destructive) { confirmingSignOut = true }
            }
        }
        .scrollContentBackground(.hidden)
        .paperBackground()
        .tint(Theme.accent)
        .navigationTitle("Settings")
        .task { await model.refreshMe() }
        .task(id: scenePhase) { await checkNotificationPermission() }
        .confirmationDialog("Sign out of Frames?", isPresented: $confirmingSignOut, titleVisibility: .visible) {
            Button("Sign out", role: .destructive) { Task { await model.signOut() } }
        } message: {
            Text("This iPhone stops getting notifications and stops sending shared-album photos.")
        }
    }

    private func notifyToggle(_ title: String, hint: String, _ key: WritableKeyPath<NotifySettings, Bool>) -> some View {
        Toggle(isOn: Binding(
            get: { model.me?.notify[keyPath: key] ?? true },
            set: { value in
                guard var notify = model.me?.notify else { return }
                notify[keyPath: key] = value
                Task { await model.setNotify(notify) }
            }
        )) {
            VStack(alignment: .leading, spacing: 2) {
                Text(title).foregroundStyle(Theme.ink)
                Text(hint).font(.footnote).foregroundStyle(Theme.secondary)
            }
        }
        .sensoryFeedback(.selection, trigger: model.me?.notify[keyPath: key])
    }

    private func isMe(_ person: String) -> Bool {
        guard let name = model.me?.user.name else { return false }
        return name.localizedCaseInsensitiveCompare(person) == .orderedSame
            || name.lowercased().hasPrefix(person.lowercased() + " ")
    }

    private func checkNotificationPermission() async {
        let settings = await UNUserNotificationCenter.current().notificationSettings()
        notificationsBlocked = settings.authorizationStatus == .denied
    }
}

#if DEBUG
#Preview("Settings") {
    let model = AppModel.sample()
    return NavigationStack { SettingsView() }
        .environment(model)
        .tint(Theme.accent)
}
#endif
