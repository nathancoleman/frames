import SwiftUI

struct AddFrameView: View {
    @Environment(FrameStore.self) private var store
    @Environment(\.dismiss) private var dismiss
    @State private var flow: SetupFlow?

    var body: some View {
        NavigationStack {
            Group {
                if let flow {
                    SetupStepsView(flow: flow, onDone: { dismiss() })
                } else {
                    chooser
                }
            }
            .navigationTitle("Add Frame")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button("Cancel") { dismiss() }
                }
            }
        }
        .interactiveDismissDisabled(flow != nil)
    }

    private var unpaired: [DiscoveredFrame] {
        store.discovery.frames.values
            .filter { store.frame($0.id) == nil }
            .sorted { $0.name < $1.name }
    }

    private var chooser: some View {
        List {
            Section {
                Button {
                    flow = SetupFlow(route: .hotspot, store: store)
                } label: {
                    Label {
                        VStack(alignment: .leading, spacing: 2) {
                            Text("New frame")
                            Text("It shows “Set up this frame” and a code.")
                                .font(.subheadline)
                                .foregroundStyle(.secondary)
                        }
                    } icon: {
                        Image(systemName: "wifi")
                    }
                }
            }
            Section {
                if unpaired.isEmpty {
                    Text("Looking for frames on this network…")
                        .foregroundStyle(.secondary)
                }
                ForEach(unpaired) { d in
                    Button {
                        flow = SetupFlow(route: .lan(d), store: store)
                    } label: {
                        Label(d.name, systemImage: "photo.on.rectangle")
                    }
                }
            } header: {
                Text("Already on this network")
            } footer: {
                Text("For a frame that's already on Wi-Fi. Hold its screen for 2 seconds to see its pairing code.")
            }
        }
    }
}

struct SetupStepsView: View {
    @Bindable var flow: SetupFlow
    var onDone: () -> Void
    @State private var code = ""
    @State private var ssid = ""
    @State private var password = ""
    @State private var otherNetwork = false
    @State private var name = ""
    @FocusState private var focused: Bool

    var body: some View {
        Form {
            switch flow.step {
            case .code:
                codeStep
            case .joining:
                progress(flow.route == .hotspot ? "Joining the frame's hotspot…" : "Pairing…")
            case .network:
                networkStep
            case .sending(let s):
                progress("Sending \(s) to the frame…")
            case .waiting(let s):
                progress("Waiting for the frame to join \(s). This takes up to a minute.")
            case .done(let info):
                doneStep(info)
            }
            if let error = flow.error {
                Section {
                    Label(error, systemImage: "exclamationmark.triangle.fill")
                        .foregroundStyle(.red)
                }
            }
        }
    }

    private var codeStep: some View {
        Section {
            TextField("1234 5678", text: $code)
                .keyboardType(.numberPad)
                .textContentType(.oneTimeCode)
                .font(.system(.title, design: .monospaced))
                .focused($focused)
                .onAppear { focused = true }
                .onChange(of: code) { _, new in code = SetupFlow.normalize(code: new) }
            Button("Continue") {
                Task { await flow.submit(code: code) }
            }
            .disabled(code.count != 8)
        } header: {
            Text("Code on the frame's screen")
        } footer: {
            if flow.route == .hotspot {
                Text("Your phone joins the frame's setup hotspot for a moment, then goes back to your Wi-Fi.")
            }
        }
    }

    private var networkStep: some View {
        Group {
            Section {
                ForEach(flow.networks) { n in
                    Button {
                        ssid = n.ssid
                        otherNetwork = false
                    } label: {
                        HStack {
                            Text(n.ssid).foregroundStyle(.primary)
                            Spacer()
                            if n.secure { Image(systemName: "lock.fill").foregroundStyle(.secondary) }
                            Image(systemName: "wifi", variableValue: Double(n.signal) / 4)
                            if ssid == n.ssid && !otherNetwork { Image(systemName: "checkmark").foregroundStyle(.tint) }
                        }
                    }
                }
                Button("Other network…") {
                    otherNetwork = true
                    ssid = ""
                }
                if otherNetwork {
                    TextField("Network name", text: $ssid)
                        .textInputAutocapitalization(.never)
                        .autocorrectionDisabled()
                }
            } header: {
                Text("Wi-Fi for the frame")
            } footer: {
                Text("The frame only sees 2.4 GHz networks.")
            }
            Section {
                SecureField("Password", text: $password)
                Button("Join") {
                    Task { await flow.join(ssid: ssid, password: password) }
                }
                .disabled(ssid.isEmpty)
            }
        }
    }

    private func doneStep(_ info: FrameInfo) -> some View {
        Section {
            Label("\(info.name) is ready", systemImage: "checkmark.circle.fill")
                .foregroundStyle(.green)
            TextField("Name", text: $name)
                .onAppear { if name.isEmpty { name = info.name } }
            Button("Done") {
                Task {
                    await flow.rename(to: name)
                    onDone()
                }
            }
        } footer: {
            Text("Give it a name like Kitchen or Grandma's, then add photos.")
        }
    }

    private func progress(_ text: String) -> some View {
        Section {
            HStack(spacing: 12) {
                ProgressView()
                Text(text)
            }
        }
    }
}
