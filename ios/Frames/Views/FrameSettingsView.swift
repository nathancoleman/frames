import SwiftUI

struct FrameSettingsView: View {
    let frameID: String
    var onRemove: () -> Void
    @Environment(FrameStore.self) private var store
    @Environment(\.dismiss) private var dismiss
    @State private var settings: FrameSettings?
    @State private var original: FrameSettings?
    @State private var error: String?
    @State private var confirmRemove = false

    static let intervals: [(String, Int)] = [
        ("10 seconds", 10), ("30 seconds", 30), ("1 minute", 60), ("5 minutes", 300),
        ("15 minutes", 900), ("1 hour", 3600), ("1 day", 86400),
    ]

    var body: some View {
        NavigationStack {
            Form {
                if let error {
                    Label(error, systemImage: "exclamationmark.triangle.fill").foregroundStyle(.red)
                }
                if settings != nil {
                    editor
                } else if error == nil {
                    ProgressView()
                }
                Section {
                    Button("Remove Frame from This Phone", role: .destructive) { confirmRemove = true }
                } footer: {
                    Text("To move the frame to another Wi-Fi network, hold its screen for 2 seconds, tap Wi-Fi setup, then add it again here.")
                }
            }
            .navigationTitle("Frame Settings")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) { Button("Cancel") { dismiss() } }
                ToolbarItem(placement: .confirmationAction) {
                    Button("Save") { Task { await save() } }
                        .disabled(settings == nil || settings == original)
                }
            }
            .task { await load() }
            .confirmationDialog("Remove this frame?", isPresented: $confirmRemove) {
                Button("Remove", role: .destructive) {
                    store.remove(frameID)
                    dismiss()
                    onRemove()
                }
            } message: {
                Text("Its photos stay on the frame. You'll need the code on its screen to add it again.")
            }
        }
    }

    @ViewBuilder
    private var editor: some View {
        let binding = Binding<FrameSettings>(get: { settings! }, set: { settings = $0 })
        Section {
            TextField("Name", text: binding.name)
        }
        Section("Slideshow") {
            Picker("Change photo every", selection: binding.intervalSeconds) {
                ForEach(Self.intervals, id: \.1) { Text($0.0).tag($0.1) }
                if !Self.intervals.contains(where: { $0.1 == binding.wrappedValue.intervalSeconds }) {
                    Text("\(binding.wrappedValue.intervalSeconds) seconds").tag(binding.wrappedValue.intervalSeconds)
                }
            }
            Toggle("Shuffle", isOn: binding.shuffle)
            Picker("Photos", selection: binding.fit) {
                Text("Fill the screen").tag("fill")
                Text("Show the whole photo").tag("fit")
            }
        }
        Section {
            Toggle("Turn off at night", isOn: Binding(
                get: { binding.wrappedValue.sleepStart != nil },
                set: { on in
                    settings?.sleepStart = on ? "22:00" : nil
                    settings?.sleepEnd = on ? "07:00" : nil
                }))
            if binding.wrappedValue.sleepStart != nil {
                DatePicker("Off at", selection: timeBinding(\.sleepStart), displayedComponents: .hourAndMinute)
                DatePicker("On at", selection: timeBinding(\.sleepEnd), displayedComponents: .hourAndMinute)
            }
        } footer: {
            Text("Uses the frame's clock.")
        }
    }

    private func timeBinding(_ key: WritableKeyPath<FrameSettings, String?>) -> Binding<Date> {
        Binding(
            get: { Self.date(from: settings?[keyPath: key] ?? "00:00") },
            set: { settings?[keyPath: key] = Self.hhmm(from: $0) })
    }

    static func date(from hhmm: String) -> Date {
        let parts = hhmm.split(separator: ":").compactMap { Int($0) }
        var c = DateComponents()
        c.hour = parts.first ?? 0
        c.minute = parts.count > 1 ? parts[1] : 0
        return Calendar.current.date(from: c) ?? .now
    }

    static func hhmm(from date: Date) -> String {
        let c = Calendar.current.dateComponents([.hour, .minute], from: date)
        return String(format: "%02d:%02d", c.hour ?? 0, c.minute ?? 0)
    }

    private func load() async {
        guard let client = store.client(for: frameID) else {
            error = FrameError.unreachable.message
            return
        }
        do {
            let s = try await client.settings()
            settings = s
            original = s
        } catch {
            self.error = error.localizedDescription
        }
    }

    private func save() async {
        guard let s = settings, let client = store.client(for: frameID) else { return }
        do {
            let saved = try await client.update(s)
            store.rename(frameID, to: saved.name)
            dismiss()
        } catch {
            self.error = error.localizedDescription
        }
    }
}
