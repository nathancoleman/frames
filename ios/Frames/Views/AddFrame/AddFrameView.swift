import SwiftUI

/// The add-frame sheet. All the logic is in `AddFrameFlow`; this draws each step.
struct AddFrameView: View {
    var onAdded: (Frame) -> Void

    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss
    @State private var flow: AddFrameFlow?

    var body: some View {
        NavigationStack {
            Group {
                if let flow {
                    AddFrameSteps(flow: flow) { frame in
                        onAdded(frame)
                        dismiss()
                    }
                }
            }
            .paperBackground()
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button("Cancel") {
                        let flow = self.flow
                        Task { await flow?.cancel() }
                        dismiss()
                    }
                }
                ToolbarItem(placement: .principal) {
                    StageDots(stage: flow?.stage ?? 0)
                }
            }
            .navigationBarTitleDisplayMode(.inline)
        }
        .interactiveDismissDisabled(flow.map { [.joining, .connecting, .checking].contains($0.step) } ?? false)
        .onAppear {
            guard flow == nil else { return }
            #if DEBUG
            if model.isSampleData {
                flow = AddFrameFlow(api: model.api, hotspot: SampleHotspot(), makeSetupClient: { _ in SampleSetupClient() })
                return
            }
            #endif
            flow = AddFrameFlow(api: model.api)
        }
        .onDisappear {
            let flow = self.flow
            Task { await flow?.cancel() }
        }
    }
}

private struct StageDots: View {
    let stage: Int

    var body: some View {
        HStack(spacing: 6) {
            ForEach(0..<4) { i in
                Capsule()
                    .fill(i <= stage ? Theme.accent : Theme.fill)
                    .frame(width: i == stage ? 28 : 16, height: 5)
            }
        }
        .animation(.snappy, value: stage)
        .accessibilityElement()
        .accessibilityLabel("Step \(stage + 1) of 4")
    }
}

private struct AddFrameSteps: View {
    @Bindable var flow: AddFrameFlow
    var onDone: (Frame) -> Void

    var body: some View {
        ZStack {
            switch flow.step {
            case .intro: IntroStep(flow: flow)
            case .scan: ScanStep(flow: flow)
            case .joining:
                WaitingStep(symbol: "wifi", text: "Joining the frame's Wi-Fi…")
            case .chooseNetwork: NetworkStep(flow: flow)
            case .connecting where flow.claimsDirectly:
                WaitingStep(symbol: "house", text: "Adding the frame to your household…")
            case .connecting:
                WaitingStep(symbol: "house", text: "The frame is joining \(flow.targetSSID). Your iPhone goes back to your Wi-Fi.",
                            detail: "This can take up to a minute and a half.")
            case .checking:
                WaitingStep(symbol: "magnifyingglass", text: "The frame didn't come online. Checking what went wrong…")
            case .failed: FailedStep(flow: flow)
            case .name, .done: NameStep(flow: flow, onDone: onDone)
            }
        }
        .transition(.asymmetric(insertion: .move(edge: .trailing).combined(with: .opacity),
                                removal: .move(edge: .leading).combined(with: .opacity)))
        .animation(.spring(response: 0.5, dampingFraction: 0.85), value: flow.step)
        .sensoryFeedback(trigger: flow.step) { _, step in
            switch step {
            case .failed: .error
            case .name: .success
            default: nil
            }
        }
    }
}

// MARK: Illustration

/// A drawn frame: black bezel, something on its screen.
private struct FrameIllustration<Screen: View>: View {
    var width: CGFloat = 220
    var portrait = false
    @ViewBuilder var screen: Screen

    var body: some View {
        let w = portrait ? width * 0.66 : width
        let h = portrait ? width : width * 0.66
        ZStack {
            RoundedRectangle(cornerRadius: 10, style: .continuous).fill(Theme.bezel)
            RoundedRectangle(cornerRadius: 4, style: .continuous)
                .fill(Color(white: 0.11))
                .overlay { screen }
                .clipShape(RoundedRectangle(cornerRadius: 4, style: .continuous))
                .padding(8)
        }
        .frame(width: w, height: h)
        .shadow(color: .black.opacity(0.25), radius: 20, y: 12)
        .accessibilityHidden(true)
    }
}

// MARK: Steps

private struct IntroStep: View {
    let flow: AddFrameFlow

    var body: some View {
        StepPage {
            FrameIllustration {
                HStack(spacing: 14) {
                    Image(systemName: "qrcode").font(.system(size: 58)).foregroundStyle(.white)
                    VStack(alignment: .leading, spacing: 4) {
                        Text("Set up this frame").font(Theme.heading(size: 12))
                        Text("Scan with Frames").font(.system(size: 9))
                            .foregroundStyle(.white.opacity(0.6))
                    }
                    .foregroundStyle(.white)
                }
            }
        } text: {
            Text("Add a frame").font(Theme.heading(.largeTitle))
            Text("Plug in the frame. In a minute it shows a code and “Set up this frame”.")
            Text("Scan the code. Your iPhone joins the frame's own Wi-Fi for a moment to send it your Wi-Fi details.")
        } footer: {
            PrimaryButton("Scan the code") { flow.begin() }
        }
    }
}

private struct ScanStep: View {
    let flow: AddFrameFlow
    @Environment(AppModel.self) private var model
    @State private var typing = !QRScannerView.isUsable
    @State private var typed = ""
    @State private var found = false

    var body: some View {
        StepPage {
            if typing {
                FrameIllustration(width: 180) {
                    Image(systemName: "keyboard").font(.system(size: 40)).foregroundStyle(.white.opacity(0.8))
                }
            } else {
                QRScannerView { code in
                    found = true
                    Task { await flow.scanned(code) }
                }
                .frame(height: 380)
                .clipShape(RoundedRectangle(cornerRadius: 26, style: .continuous))
                .overlay {
                    RoundedRectangle(cornerRadius: 20, style: .continuous)
                        .strokeBorder(.white, lineWidth: 3)
                        .frame(width: 200, height: 200)
                        .scaleEffect(found ? 0.9 : 1)
                        .animation(.spring(response: 0.3, dampingFraction: 0.5), value: found)
                        .allowsHitTesting(false)
                }
                .accessibilityLabel("Camera. Point it at the frame's code.")
            }
        } text: {
            if typing {
                Text("Enter the code").font(Theme.heading(.largeTitle))
                Text(QRScannerView.isUsable
                     ? "Paste the setup link from the frame's code."
                     : "This iPhone can't scan codes here. Paste the setup link from the frame's code.")
                TextField("frames://setup?…", text: $typed, axis: .vertical)
                    .textInputAutocapitalization(.never)
                    .autocorrectionDisabled()
                    .keyboardType(.URL)
                    .padding(14)
                    .background(Theme.card, in: RoundedRectangle(cornerRadius: 14, style: .continuous))
            } else {
                Text("Point at the frame's code").font(Theme.heading(.title2))
                Text("The code holds the frame's setup Wi-Fi and a one-time key that makes it yours.")
                    .foregroundStyle(Theme.secondary)
            }
            if let error = flow.scanError {
                Label(error, systemImage: "exclamationmark.triangle.fill")
                    .font(.subheadline)
                    .foregroundStyle(Theme.offline)
            }
        } footer: {
            if typing {
                PrimaryButton("Continue", disabled: typed.isEmpty) {
                    Task { await flow.scanned(typed) }
                }
                if QRScannerView.isUsable {
                    Button("Scan instead") { typing = false }.frame(minHeight: 44)
                }
            } else {
                Button("Enter the code instead") { typing = true }.frame(minHeight: 44)
            }
        }
        .sensoryFeedback(.impact, trigger: found)
        .onAppear {
            #if DEBUG
            if model.isSampleData { typing = true; typed = SampleMode.setupCode }
            #endif
        }
    }
}

private struct NetworkStep: View {
    @Bindable var flow: AddFrameFlow
    @FocusState private var focused: Field?

    enum Field { case ssid, password }

    var body: some View {
        Form {
            Section {
                VStack(spacing: 14) {
                    Image(systemName: "wifi")
                        .font(.system(size: 44, weight: .medium))
                        .foregroundStyle(Theme.accent)
                        .accessibilityHidden(true)
                    Text("Which Wi-Fi should this frame use?")
                        .font(Theme.heading(.title2))
                        .foregroundStyle(Theme.ink)
                        .multilineTextAlignment(.center)
                }
                .frame(maxWidth: .infinity)
                .listRowBackground(Color.clear)
            }
            Section {
                ForEach(flow.networks) { network in
                    let selected = !flow.usesOtherNetwork && flow.selectedSSID == network.ssid
                    Button {
                        flow.usesOtherNetwork = false
                        flow.selectedSSID = network.ssid
                        focused = network.secure ? .password : nil
                    } label: {
                        HStack {
                            Image(systemName: "checkmark")
                                .fontWeight(.semibold)
                                .opacity(selected ? 1 : 0)
                                .foregroundStyle(Theme.accent)
                            Text(network.ssid).foregroundStyle(Theme.ink)
                            Spacer()
                            if network.secure { Image(systemName: "lock.fill").font(.caption).foregroundStyle(Theme.secondary) }
                            Image(systemName: "wifi", variableValue: Double(network.signal) / 4)
                                .foregroundStyle(Theme.secondary)
                        }
                        .frame(minHeight: 32)
                    }
                    .accessibilityAddTraits(selected ? .isSelected : [])
                }
                Button {
                    flow.usesOtherNetwork = true
                    flow.selectedSSID = nil
                    focused = .ssid
                } label: {
                    HStack {
                        Image(systemName: "checkmark")
                            .fontWeight(.semibold)
                            .opacity(flow.usesOtherNetwork ? 1 : 0)
                            .foregroundStyle(Theme.accent)
                        Text("Other network…").foregroundStyle(Theme.ink)
                    }
                    .frame(minHeight: 32)
                }
                if flow.usesOtherNetwork {
                    TextField("Network name", text: $flow.otherSSID)
                        .textInputAutocapitalization(.never)
                        .autocorrectionDisabled()
                        .focused($focused, equals: .ssid)
                        .submitLabel(.next)
                        .onSubmit { focused = .password }
                }
            } header: {
                Text("Networks the frame can see")
            }

            if flow.targetIsSecure && !flow.targetSSID.isEmpty {
                Section {
                    SecureField("Password", text: $flow.password)
                        .textContentType(.password)
                        .focused($focused, equals: .password)
                        .submitLabel(.go)
                        .onSubmit { connect() }
                } header: {
                    Text("Password for \(flow.targetSSID)")
                }
            }

            Section {
                PrimaryButton("Connect", disabled: !flow.canConnect, action: connect)
                    .listRowBackground(Color.clear)
                    .listRowInsets(EdgeInsets())
            } footer: {
                Text("This frame works with 2.4 GHz Wi-Fi only. A guest or IoT network is best.")
            }
        }
        .scrollContentBackground(.hidden)
        .animation(.snappy, value: flow.usesOtherNetwork)
        .animation(.snappy, value: flow.selectedSSID)
    }

    private func connect() {
        guard flow.canConnect else { return }
        focused = nil
        Task { await flow.connect() }
    }
}

private struct WaitingStep: View {
    let symbol: String
    let text: String
    var detail: String?
    @State private var pulse = false
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    var body: some View {
        VStack(spacing: 28) {
            Spacer()
            FrameIllustration(width: 200) {
                Image(systemName: symbol)
                    .font(.system(size: 40, weight: .medium))
                    .foregroundStyle(.white)
                    .symbolEffect(.pulse, options: .repeating, isActive: !reduceMotion)
            }
            .scaleEffect(pulse ? 1.04 : 0.97)
            .onAppear {
                guard !reduceMotion else { return }
                withAnimation(.easeInOut(duration: 1.2).repeatForever(autoreverses: true)) { pulse = true }
            }
            VStack(spacing: 8) {
                Text(text)
                    .font(.title3.weight(.medium))
                    .foregroundStyle(Theme.ink)
                    .multilineTextAlignment(.center)
                if let detail {
                    Text(detail).font(.subheadline).foregroundStyle(Theme.secondary)
                }
            }
            .padding(.horizontal, 32)
            Spacer()
            Spacer()
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
        .accessibilityElement(children: .combine)
    }
}

private struct FailedStep: View {
    let flow: AddFrameFlow

    var body: some View {
        StepPage {
            FrameIllustration(width: 200) {
                Image(systemName: "wifi.exclamationmark")
                    .font(.system(size: 40, weight: .medium))
                    .foregroundStyle(Theme.accent)
            }
        } text: {
            Text(title).font(Theme.heading(.largeTitle))
            Text(flow.failure ?? "Something went wrong.")
            if flow.canJoinManually, let hotspot = flow.code?.hotspot {
                ManualJoinCard(ssid: hotspot.ssid, password: hotspot.passphrase)
            }
        } footer: {
            if flow.canJoinManually {
                PrimaryButton("I've joined it") { Task { await flow.joinedManually() } }
                Button("Try joining automatically again") { Task { await flow.retry() } }
                    .font(.body.weight(.medium))
            } else {
                PrimaryButton(retryLabel) { Task { await flow.retry() } }
            }
        }
    }

    private var title: String {
        switch flow.retryPoint {
        case .scan: "Couldn't add this frame"
        case .join: "Couldn't reach the frame"
        case .network: "The frame isn't online"
        }
    }

    private var retryLabel: String {
        switch flow.retryPoint {
        case .scan: "Scan the code again"
        case .join: "Try again"
        case .network: "Choose Wi-Fi again"
        }
    }
}

/// The frame's Wi-Fi name and password, for joining it in Settings when the iPhone can't join
/// it from the app.
private struct ManualJoinCard: View {
    let ssid: String
    let password: String
    @State private var copied = false

    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            Text("In Settings › Wi-Fi, tap **\(ssid)** and enter this password:")
            HStack {
                Text(password)
                    .font(.system(.title2, design: .monospaced).weight(.semibold))
                    .textSelection(.enabled)
                Spacer()
                Button {
                    UIPasteboard.general.string = password
                    copied = true
                } label: {
                    Label(copied ? "Copied" : "Copy", systemImage: copied ? "checkmark" : "doc.on.doc")
                }
                .buttonStyle(.bordered)
                .sensoryFeedback(.success, trigger: copied)
            }
            Text("Then come back here.")
                .foregroundStyle(Theme.secondary)
        }
        .padding(16)
        .background(Theme.fill, in: RoundedRectangle(cornerRadius: 16, style: .continuous))
    }
}

private struct NameStep: View {
    @Bindable var flow: AddFrameFlow
    var onDone: (Frame) -> Void
    @State private var appeared = false

    /// The new frame as it will be: the typed name and chosen orientation.
    private var previewFrame: Frame? {
        guard var frame = flow.frame else { return nil }
        frame.name = flow.name.isEmpty ? AddFrameFlow.defaultName : flow.name
        frame.orientation = flow.orientation
        return frame
    }

    var body: some View {
        StepPage {
            if let frame = previewFrame {
                FrameCard(frame: frame)
                    .frame(height: 260)
                    .scaleEffect(appeared ? 1 : 0.85)
                    .opacity(appeared ? 1 : 0)
                    .onAppear { withAnimation(.spring(response: 0.6, dampingFraction: 0.7).delay(0.1)) { appeared = true } }
            }
        } text: {
            Text("Name your frame").font(Theme.heading(.largeTitle))
            Text("The frame is online and linked to your account.").foregroundStyle(Theme.secondary)
            VStack(alignment: .leading, spacing: 6) {
                Text("Name").font(.subheadline).foregroundStyle(Theme.secondary)
                TextField("Living room", text: $flow.name)
                    .font(.title3)
                    .submitLabel(.done)
                    .padding(14)
                    .background(Theme.card, in: RoundedRectangle(cornerRadius: 14, style: .continuous))
            }
            VStack(alignment: .leading, spacing: 6) {
                Text("Orientation").font(.subheadline).foregroundStyle(Theme.secondary)
                ChoiceControl(options: flow.frame?.hasMotionSensor == true ? Orientation.allCases : [.landscape, .portrait],
                              selection: $flow.orientation, label: \.label,
                              glyph: { AnyView(OrientationGlyph(orientation: $0)) })
            }
            if let error = flow.saveError {
                Text(error).font(.subheadline).foregroundStyle(Theme.offline)
            }
        } footer: {
            PrimaryButton("Add frame", busy: flow.isSaving) {
                Task { if let frame = await flow.finish() { onDone(frame) } }
            }
        }
    }
}

// MARK: Layout helpers

/// A full-height step: illustration up top, words below, the action pinned to the bottom.
private struct StepPage<Art: View, Words: View, Footer: View>: View {
    @ViewBuilder var art: Art
    @ViewBuilder var text: Words
    @ViewBuilder var footer: Footer

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 28) {
                art
                    .frame(maxWidth: .infinity)
                    .padding(.top, 24)
                VStack(alignment: .leading, spacing: 14) {
                    text
                }
                .font(.body)
                .foregroundStyle(Theme.ink)
            }
            .frame(maxWidth: .infinity, alignment: .leading)
            .padding(.horizontal, 24)
        }
        .scrollBounceBehavior(.basedOnSize)
        .safeAreaInset(edge: .bottom) {
            VStack(spacing: 8) { footer }
                .padding(.horizontal, 24)
                .padding(.vertical, 12)
        }
    }
}

private struct PrimaryButton: View {
    let title: String
    var disabled = false
    var busy = false
    let action: () -> Void

    init(_ title: String, disabled: Bool = false, busy: Bool = false, action: @escaping () -> Void) {
        self.title = title
        self.disabled = disabled
        self.busy = busy
        self.action = action
    }

    var body: some View {
        Button(action: action) {
            ZStack {
                Text(title).opacity(busy ? 0 : 1)
                if busy { ProgressView().tint(.white) }
            }
            .font(.body.weight(.semibold))
            .frame(maxWidth: .infinity, minHeight: 30)
        }
        .buttonStyle(.borderedProminent)
        .controlSize(.large)
        .disabled(disabled || busy)
    }
}

#if DEBUG
#Preview("Add a frame") {
    AddFrameView { _ in }
        .environment(AppModel.sample())
        .tint(Theme.accent)
}
#endif
